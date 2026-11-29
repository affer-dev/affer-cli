package rsi

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const (
	maxTrackedSessions  = 32
	maxTrackedEvidences = 256
)

// Ledger manages the persistent JSONL Self-Improvement Memory (SIM) store.
type Ledger struct {
	path    string
	entries map[string]*SIMEntry // keyed by SIMEntry.Key
}

// OpenLedger loads a SIM ledger from JSONL on disk (empty if missing).
func OpenLedger(path string) (*Ledger, error) {
	l := &Ledger{
		path:    path,
		entries: make(map[string]*SIMEntry),
	}
	if strings.TrimSpace(path) == "" {
		return l, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("rsi: open ledger: %w", err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e SIMEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("rsi: parse ledger line %d: %w", lineNo, err)
		}
		if e.Key == "" {
			e.Key = clusterKey(e.FailureClass, e.ModelFamily, e.Tool, e.Signature)
		}
		if e.Status == "" {
			e.Status = StatusOpen
		}
		l.entries[e.Key] = &e
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("rsi: scan ledger: %w", err)
	}
	return l, nil
}

// Path returns the filesystem path backing the ledger.
func (l *Ledger) Path() string {
	return l.path
}

// Count returns total entries stored in the ledger.
func (l *Ledger) Count() int {
	return len(l.entries)
}

func clusterKey(class FailureClass, modelFamily, tool, signature string) string {
	raw := string(class) + "|" + strings.ToLower(strings.TrimSpace(modelFamily)) + "|" +
		strings.ToLower(strings.TrimSpace(tool)) + "|" + strings.TrimSpace(signature)
	sum := sha256.Sum256([]byte(raw))
	return "sim_" + hex.EncodeToString(sum[:8])
}

// Upsert merges raw Signals into the ledger idempotently by EvidenceID.
func (l *Ledger) Upsert(signals []Signal) (created, updated int) {
	seenThisPass := make(map[string]bool)
	for _, sig := range signals {
		key := clusterKey(sig.Class, sig.ModelFamily, sig.Tool, sig.Signature)
		e, exists := l.entries[key]
		if !exists {
			e = &SIMEntry{
				ID:             key,
				Key:            key,
				FailureClass:   sig.Class,
				ModelFamily:    sig.ModelFamily,
				HarnessVersion: sig.HarnessVersion,
				Tool:           sig.Tool,
				PermissionMode: sig.PermissionMode,
				Signature:      sig.Signature,
				ProblemSummary: sig.Summary,
				SampleTrace:    sig.TraceExcerpt,
				TargetLayer:    sig.TargetLayer,
				Hypothesis:     sig.Hypothesis,
				Status:         StatusOpen,
				FirstSeenAt:    sig.Timestamp,
				LastSeenAt:     sig.Timestamp,
			}
			l.entries[key] = e
			created++
		}

		// Idempotency: ignore signals whose evidence ID was already recorded.
		if sig.EvidenceID != "" && slices.Contains(e.EvidenceIDs, sig.EvidenceID) {
			continue
		}

		e.Occurrences++
		if sig.EvidenceID != "" {
			e.EvidenceIDs = appendCappedUnique(e.EvidenceIDs, sig.EvidenceID, maxTrackedEvidences)
		}
		if sig.SessionID != "" {
			e.SessionIDs = appendCappedUnique(e.SessionIDs, sig.SessionID, maxTrackedSessions)
		}
		if sig.Model != "" {
			e.ModelsSeen = appendCappedUnique(e.ModelsSeen, sig.Model, maxTrackedSessions)
		}
		if sig.HarnessVersion != "" {
			e.HarnessVersion = sig.HarnessVersion
			e.HarnessVersionsSeen = appendCappedUnique(e.HarnessVersionsSeen, sig.HarnessVersion, maxTrackedSessions)
		}
		if sig.PermissionMode != "" {
			e.PermissionMode = sig.PermissionMode
			e.ModesSeen = appendCappedUnique(e.ModesSeen, sig.PermissionMode, 8)
		}
		if sig.Timestamp > 0 {
			if e.FirstSeenAt == 0 || sig.Timestamp < e.FirstSeenAt {
				e.FirstSeenAt = sig.Timestamp
			}
			if sig.Timestamp > e.LastSeenAt {
				e.LastSeenAt = sig.Timestamp
			}
		}
		if e.SampleTrace == "" && sig.TraceExcerpt != "" {
			e.SampleTrace = sig.TraceExcerpt
		}
		if exists && !seenThisPass[key] {
			updated++
		}
		seenThisPass[key] = true
	}
	return created, updated
}

func appendCappedUnique(dst []string, val string, capLimit int) []string {
	if val == "" || slices.Contains(dst, val) {
		return dst
	}
	dst = append(dst, val)
	if capLimit > 0 && len(dst) > capLimit {
		dst = dst[len(dst)-capLimit:]
	}
	return dst
}

// Entries returns matching SIM entries sorted with open entries and highest occurrence first.
func (l *Ledger) Entries(f FilterOptions) []SIMEntry {
	var out []SIMEntry
	famFilter := strings.ToLower(strings.TrimSpace(f.ModelFamily))
	statusFilter := strings.ToLower(strings.TrimSpace(f.Status))

	for _, e := range l.entries {
		if f.Class != "" && e.FailureClass != f.Class {
			continue
		}
		if statusFilter != "" && strings.ToLower(e.Status) != statusFilter {
			continue
		}
		if famFilter != "" && !strings.Contains(strings.ToLower(e.ModelFamily), famFilter) {
			matchedModel := false
			for _, m := range e.ModelsSeen {
				if strings.Contains(strings.ToLower(m), famFilter) {
					matchedModel = true
					break
				}
			}
			if !matchedModel {
				continue
			}
		}
		out = append(out, cloneEntry(*e))
	}

	sort.Slice(out, func(i, j int) bool {
		ri, rj := statusRank(out[i].Status), statusRank(out[j].Status)
		if ri != rj {
			return ri < rj
		}
		if out[i].Occurrences != out[j].Occurrences {
			return out[i].Occurrences > out[j].Occurrences
		}
		if out[i].LastSeenAt != out[j].LastSeenAt {
			return out[i].LastSeenAt > out[j].LastSeenAt
		}
		return out[i].Key < out[j].Key
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out
}

func statusRank(s string) int {
	switch s {
	case StatusOpen:
		return 0
	case StatusProposed:
		return 1
	case StatusVerified:
		return 2
	case StatusPruned:
		return 3
	default:
		return 4
	}
}

func cloneEntry(e SIMEntry) SIMEntry {
	e.ModelsSeen = slices.Clone(e.ModelsSeen)
	e.HarnessVersionsSeen = slices.Clone(e.HarnessVersionsSeen)
	e.ModesSeen = slices.Clone(e.ModesSeen)
	e.SessionIDs = slices.Clone(e.SessionIDs)
	e.EvidenceIDs = slices.Clone(e.EvidenceIDs)
	return e
}

// Find locates one SIM entry by exact ID/Key or unique prefix.
func (l *Ledger) Find(idOrPrefix string) (*SIMEntry, error) {
	q := strings.TrimSpace(idOrPrefix)
	if q == "" {
		return nil, fmt.Errorf("entry id required")
	}
	if e, ok := l.entries[q]; ok {
		cp := cloneEntry(*e)
		return &cp, nil
	}
	var matches []*SIMEntry
	for _, e := range l.entries {
		if strings.HasPrefix(e.ID, q) || strings.HasPrefix(e.Key, q) {
			matches = append(matches, e)
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("SIM entry %q not found", idOrPrefix)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("SIM entry prefix %q is ambiguous (%d matches)", idOrPrefix, len(matches))
	}
	cp := cloneEntry(*matches[0])
	return &cp, nil
}

// SetStatus transitions the status of the matching SIM entry.
func (l *Ledger) SetStatus(idOrPrefix, status string) (*SIMEntry, error) {
	return l.SetStatusWithVersion(idOrPrefix, status, "")
}

// SetStatusWithVersion updates entry status and optionally records the verifying harness version.
func (l *Ledger) SetStatusWithVersion(idOrPrefix, status, harnessVersion string) (*SIMEntry, error) {
	norm := strings.ToLower(strings.TrimSpace(status))
	if !IsValidStatus(norm) {
		return nil, fmt.Errorf("invalid status %q (want open|proposed|verified|pruned)", status)
	}
	found, err := l.Find(idOrPrefix)
	if err != nil {
		return nil, err
	}
	ent := l.entries[found.Key]
	ent.Status = norm
	if v := strings.TrimSpace(harnessVersion); v != "" {
		ent.HarnessVersion = v
		ent.HarnessVersionsSeen = appendCappedUnique(ent.HarnessVersionsSeen, v, maxTrackedSessions)
	}
	cp := cloneEntry(*ent)
	return &cp, nil
}

// Save atomically persists the ledger sorted deterministically to JSONL.
func (l *Ledger) Save() error {
	if strings.TrimSpace(l.path) == "" {
		return nil
	}
	all := l.Entries(FilterOptions{})
	return writeFileAtomic(l.path, func(w io.Writer) error {
		bw := bufio.NewWriter(w)
		for _, e := range all {
			b, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if _, err := bw.Write(b); err != nil {
				return err
			}
			if err := bw.WriteByte('\n'); err != nil {
				return err
			}
		}
		return bw.Flush()
	})
}

func writeFileAtomic(targetPath string, writeFn func(io.Writer) error) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("rsi: create dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".rsi-*.tmp")
	if err != nil {
		return fmt.Errorf("rsi: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := writeFn(tmp); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("rsi: save %s: %w", filepath.Base(targetPath), err)
	}
	cleanup = false
	return nil
}
