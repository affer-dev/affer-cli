package paths

import (
	"os"
	"path/filepath"
)

// CanonicalPath returns an absolute, cleaned path with symlinks resolved.
// For paths that do not exist yet, it resolves the nearest existing ancestor
// and re-appends the missing tail, so a symlinked parent directory is still
// detected before a file is created through it.
func CanonicalPath(p string) string {
	return canonicalPath(p, 0)
}

func canonicalPath(p string, links int) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	abs = filepath.Clean(abs)
	if links >= 255 {
		return abs // a symlink loop cannot be followed by filesystem writes either
	}

	var tail []string
	cur := abs
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved)
		}
		// EvalSymlinks fails for a dangling link, but a write through that
		// link can still create its target. Resolve it before appending the
		// nonexistent tail, including links to nonexistent directories.
		if info, err := os.Lstat(cur); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if target, err := os.Readlink(cur); err == nil {
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(cur), target)
				}
				for i := len(tail) - 1; i >= 0; i-- {
					target = filepath.Join(target, tail[i])
				}
				return canonicalPath(target, links+1)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
