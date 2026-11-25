package checkpoint

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
)

// Version markers for the first snapshot of a path.
const (
	VersionInitial       = "initial"
	VersionInitialAbsent = "initial:absent"
)

var mu sync.Mutex // guards snapshot and rewind operations

// SnapshotBefore records the PRE-edit disk state of path for the given
// session/message. SnapshotAfter records the POST-edit state. Both use
// the same versioning: the first snapshot of a path is "initial" (file
// exists, possibly empty) or "initial:absent" (file did not exist);
// subsequent snapshots are v1, v2, ... Content identical to the latest
// snapshot is not stored again.
func SnapshotBefore(st *store.Store, sessionID, messageID, path string) (*schema.Snapshot, error) {
	mu.Lock()
	defer mu.Unlock()
	return snapshot(st, sessionID, messageID, path)
}

func SnapshotAfter(st *store.Store, sessionID, messageID, path string) (*schema.Snapshot, error) {
	mu.Lock()
	defer mu.Unlock()
	return snapshot(st, sessionID, messageID, path)
}

func snapshot(st *store.Store, sessionID, messageID, path string) (*schema.Snapshot, error) {
	content, exists, err := readFileIfExists(path)
	if err != nil {
		return nil, err
	}

	existing, err := st.SnapshotsForSession(sessionID, path)
	if err != nil {
		return nil, err
	}

	// Dedupe: same content + same existence as the latest snapshot.
	if len(existing) > 0 {
		last := existing[len(existing)-1]
		lastAbsent := last.Version == VersionInitialAbsent
		if lastAbsent {
			if !exists {
				return nil, nil // both absent: skip
			}
		} else if exists && last.Content == content {
			return nil, nil // identical content: skip
		}
	}

	version := nextVersion(existing, exists)
	sn := &schema.Snapshot{
		ID:          fmt.Sprintf("snap_%s_%s_%s_%d", sessionID, shortPath(path), strings.ReplaceAll(version, ":", "_"), len(existing)+1),
		SessionID:   sessionID,
		MessageID:   messageID,
		Path:        path,
		Content:     content,
		Version:     version,
		TimeCreated: nowMillis(),
	}
	if err := st.SnapshotInsert(sn); err != nil {
		return nil, err
	}
	return sn, nil
}

func nextVersion(existing []schema.Snapshot, exists bool) string {
	if len(existing) == 0 {
		if exists {
			return VersionInitial
		}
		return VersionInitialAbsent
	}
	// Count explicit numbered versions.
	n := 0
	for _, s := range existing {
		if strings.HasPrefix(s.Version, "v") {
			if i, err := strconv.Atoi(strings.TrimPrefix(s.Version, "v")); err == nil && i > n {
				n = i
			}
		}
	}
	return fmt.Sprintf("v%d", n+1)
}

// RewindMode selects what a rewind restores.
type RewindMode string

const (
	RewindCode         RewindMode = "code"
	RewindConversation RewindMode = "conversation"
	RewindBoth         RewindMode = "both"
)

// Rewind rolls the workspace files and/or conversation back to the
// state captured at the checkpoint identified by checkpointID, or by
// the message cutoffMessageID. root is the workspace directory that
// relative snapshot paths are resolved against.
func Rewind(st *store.Store, root string, mode RewindMode, checkpointID, sessionID, cutoffMessageID string) error {
	mu.Lock()
	defer mu.Unlock()

	snaps, err := st.AllSessionSnapshots(sessionID)
	if err != nil {
		return err
	}

	// Locate the cutoff index in the chronological snapshot list.
	cutoffIdx := len(snaps)
	if checkpointID != "" {
		found := false
		for i, s := range snaps {
			if s.ID == checkpointID {
				cutoffIdx = i
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("checkpoint: unknown checkpoint %s", checkpointID)
		}
	}
	cutoffMsg := cutoffMessageID

	doCode := mode == RewindCode || mode == RewindBoth
	doConv := mode == RewindConversation || mode == RewindBoth

	if doCode {
		if err := rewindFiles(st, root, sessionID, snaps, cutoffIdx); err != nil {
			return err
		}
	}
	if doConv {
		if cutoffMsg == "" {
			return fmt.Errorf("checkpoint: conversation rewind requires a message cutoff")
		}
		if err := st.DeleteMessagesAfter(sessionID, cutoffMsg); err != nil {
			return err
		}
	}
	return nil
}

func rewindFiles(st *store.Store, root, sessionID string, snaps []schema.Snapshot, cutoffIdx int) error {
	paths, err := st.AllSessionPaths(sessionID)
	if err != nil {
		return err
	}

	// targetByPath holds the restore target per path.
	targets := map[string]snapshotTarget{}

	// Seed with the initial snapshot of every touched path.
	for _, p := range paths {
		for _, s := range snaps {
			if s.Path == p {
				switch s.Version {
				case VersionInitial:
					targets[p] = snapshotTarget{exists: true, content: s.Content}
				case VersionInitialAbsent:
					targets[p] = snapshotTarget{exists: false}
				}
				break // first chronologically
			}
		}
	}

	// Overlay snapshots before the cutoff, chronological last-wins.
	for i := 0; i < cutoffIdx && i < len(snaps); i++ {
		s := snaps[i]
		if s.Version == VersionInitialAbsent {
			// Seed already carries the correct "delete" target.
			continue
		}
		targets[s.Path] = snapshotTarget{exists: true, content: s.Content}
	}

	for relPath, t := range targets {
		full := resolvePath(root, relPath)
		if !t.exists {
			if _, err := os.Lstat(full); err == nil {
				if err := os.Remove(full); err != nil {
					return fmt.Errorf("checkpoint: delete %s: %w", full, err)
				}
			}
			continue
		}
		if cur, _, err := readFileIfExists(full); err == nil && cur == t.content {
			continue // already in target state
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return fmt.Errorf("checkpoint: mkdir %s: %w", filepath.Dir(full), err)
		}
		if err := os.WriteFile(full, []byte(t.content), 0o644); err != nil {
			return fmt.Errorf("checkpoint: write %s: %w", full, err)
		}
	}
	return nil
}

type snapshotTarget struct {
	exists  bool
	content string
}

func resolvePath(root, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(root, p)
}

func readFileIfExists(path string) (string, bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("checkpoint: read %s: %w", path, err)
	}
	return string(b), true, nil
}

func shortPath(p string) string {
	p = strings.ReplaceAll(p, string(os.PathSeparator), "_")
	if len(p) > 32 {
		p = p[len(p)-32:]
	}
	return p
}

func nowMillis() int64 {
	return time.Now().UnixMilli()
}
