package version

import (
	"encoding/json"
	"os"
	"testing"
)

func TestVersionMatchesPackageJSON(t *testing.T) {
	data, err := os.ReadFile("../../package.json")
	if err != nil {
		t.Fatalf("read package.json: %v", err)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		t.Fatalf("parse package.json: %v", err)
	}
	if pkg.Version != Version {
		t.Fatalf("package.json version %q != version.Version %q", pkg.Version, Version)
	}
}
