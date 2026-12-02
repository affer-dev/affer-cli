package tools

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// gitFileWalk delegates ignore semantics (nested rules, negation, global
// excludes, and tracked files) to Git. Standalone directories and hosts
// without Git fall back to the normal pruned filesystem walk.
func gitFileWalk(root string, fn func(string, os.DirEntry) error) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z", "--", ".")
	cmd.Dir = root
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, nil
	}
	if err := cmd.Start(); err != nil {
		return false, nil
	}
	reader := bufio.NewReader(stdout)
	seen := false
	for {
		rel, readErr := reader.ReadString(0)
		if readErr != nil {
			waitErr := cmd.Wait()
			if readErr != io.EOF {
				return true, readErr
			}
			if waitErr != nil {
				if ctx.Err() != nil {
					return true, ctx.Err()
				}
				if seen {
					return true, waitErr
				}
				return false, nil
			}
			return true, nil
		}
		seen = true
		rel = strings.TrimSuffix(rel, "\x00")
		parts := strings.Split(filepath.ToSlash(rel), "/")
		skip := false
		for _, part := range parts[:len(parts)-1] {
			if skipDirs[part] {
				skip = true
				break
			}
		}
		if skip || !pathInside(root, filepath.Join(root, rel)) {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, rel))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := fn(rel, fs.FileInfoToDirEntry(info)); err != nil {
			cancel()
			_ = cmd.Wait()
			return true, err
		}
	}
}
