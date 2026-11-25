// Package paths resolves project roots and XDG config/data directories.
package paths

import (
	"os"
	"path/filepath"
	"strings"
)

// GlobalConfigDir returns $XDG_CONFIG_HOME/affer, falling back to ~/.config/affer.
func GlobalConfigDir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "affer")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".affer"
	}
	return filepath.Join(home, ".config", "affer")
}

// GlobalConfigPath is the global affer.json path.
func GlobalConfigPath() string { return filepath.Join(GlobalConfigDir(), "affer.json") }

// AuthPath is the auth.json path.
func AuthPath() string { return filepath.Join(GlobalConfigDir(), "auth.json") }

// ServerTokenPath is the local server bearer token path.
func ServerTokenPath() string { return filepath.Join(GlobalConfigDir(), "server-token") }

// DataDir returns the effective data directory: $AFFER_DATA_DIR wins,
// then $XDG_DATA_HOME/affer, then ~/.local/share/affer.
func DataDir() string {
	if v := os.Getenv("AFFER_DATA_DIR"); v != "" {
		return v
	}
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "affer")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".local/share/affer"
	}
	return filepath.Join(home, ".local", "share", "affer")
}

// DefaultDBPath returns <dataDir>/state.db, creating the directory.
func DefaultDBPath(dataDir string) string {
	if dataDir == "" {
		dataDir = DataDir()
	}
	_ = os.MkdirAll(dataDir, 0o755)
	return filepath.Join(dataDir, "state.db")
}

// FindProjectRoot walks up from start until a .git or package.json
// marker is found; falls back to start.
func FindProjectRoot(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return start
	}
	for {
		for _, marker := range []string{".git", "package.json"} {
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return start
		}
		dir = parent
	}
}

// FindProjectConfig returns the nearest affer.json walking up from start,
// or "" when none exists.
func FindProjectConfig(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for {
		p := filepath.Join(dir, "affer.json")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// IsLocalHost reports whether host is a local endpoint (no API key required).
func IsLocalHost(host string) bool {
	h := strings.ToLower(host)
	h = strings.TrimSuffix(h, ".")
	if h == "localhost" || strings.HasSuffix(h, ".local") || !strings.Contains(h, ".") {
		return true
	}
	for _, p := range []string{"127.", "10.", "192.168.", "172.16.", "172.17.", "172.18.",
		"172.19.", "172.20.", "172.21.", "172.22.", "172.23.", "172.24.", "172.25.",
		"172.26.", "172.27.", "172.28.", "172.29.", "172.30.", "172.31."} {
		if strings.HasPrefix(h, p) {
			return true
		}
	}
	return false
}
