package context

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportBoundaryRefusal(t *testing.T) {
	dir := t.TempDir()
	// memory file tries to import outside its directory
	m := filepath.Join(dir, "AFFER.md")
	os.WriteFile(m, []byte("# memory\n@/etc/passwd\n@../../outside.md\n"), 0o644)
	out, _ := ExpandImports("# memory\n@/etc/passwd\n@../../outside.md\n", dir, 5)
	if !strings.Contains(out, "escapes") {
		t.Errorf("escape not refused: %q", out)
	}
	_ = m
}

func TestImportInsideBoundaryOK(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "child.md"), []byte("child content"), 0o644)
	os.WriteFile(filepath.Join(dir, "AFFER.md"), []byte("@child.md"), 0o644)
	out, _ := ExpandImports("@child.md", dir, 5)
	if !strings.Contains(out, "child content") {
		t.Errorf("in-bounds import failed: %q", out)
	}
}

func TestImportDepthLimit(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.md"), []byte("@b.md"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.md"), []byte("leaf"), 0o644)
	out, _ := ExpandImports("@a.md", dir, 1)
	if strings.Contains(out, "leaf") {
		t.Errorf("depth limit not enforced: %q", out)
	}
	out2, _ := ExpandImports("@a.md", dir, 2)
	if !strings.Contains(out2, "leaf") {
		t.Errorf("depth-2 import should resolve: %q", out2)
	}
}

func TestLoadHierarchyDedup(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "AFFER.md"), []byte("user memory"), 0o644)
	os.WriteFile(filepath.Join(root, "AFFER.md"), []byte("project memory"), 0o644)
	os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("agents"), 0o644)

	files, err := Load(Options{Root: root, Home: home})
	if err != nil {
		t.Fatal(err)
	}
	joined := ""
	for _, f := range files {
		joined += f.Content + "|"
	}
	if !strings.Contains(joined, "user memory") || !strings.Contains(joined, "project memory") || !strings.Contains(joined, "agents") {
		t.Errorf("hierarchy incomplete: %q", joined)
	}
	// user before project
	if strings.Index(joined, "user memory") > strings.Index(joined, "project memory") {
		t.Errorf("order wrong: %q", joined)
	}
}

func TestComputeContextBudget(t *testing.T) {
	if ComputeContextBudget(0, 100) != 0 {
		t.Error("zero window must give 0")
	}
	if ComputeContextBudget(-5, 100) != 0 {
		t.Error("negative window must give 0")
	}
	if got := ComputeContextBudget(1000, 100); got != 900 {
		t.Errorf("budget = %d", got)
	}
}

func TestSubtreeLazyLoad(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "pkg")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "AFFER.md"), []byte("pkg rules"), 0o644)
	files := LoadSubtree(root, filepath.Join(sub, "x.go"))
	if len(files) != 1 || !strings.Contains(files[0].Content, "pkg rules") {
		t.Errorf("subtree load failed: %+v", files)
	}
}
