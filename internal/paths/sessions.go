package paths

import "path/filepath"

func resolveDataDir(dataDir string) string {
	if dataDir != "" {
		return dataDir
	}
	return DataDir()
}

// SessionsDir returns the active rollout sessions directory under dataDir.
func SessionsDir(dataDir string) string {
	return filepath.Join(resolveDataDir(dataDir), "sessions")
}

// ArchivedSessionsDir returns the archived rollout sessions directory under dataDir.
func ArchivedSessionsDir(dataDir string) string {
	return filepath.Join(resolveDataDir(dataDir), "archived_sessions")
}

// SessionIndexPath returns the append-only session_index.jsonl path under dataDir.
func SessionIndexPath(dataDir string) string {
	return filepath.Join(resolveDataDir(dataDir), "session_index.jsonl")
}

// LocksDir returns the advisory session lock directory under dataDir.
func LocksDir(dataDir string) string {
	return filepath.Join(resolveDataDir(dataDir), "locks")
}
