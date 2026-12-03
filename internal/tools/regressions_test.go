package tools

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func canonicalExistingForTest(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(resolved)
}

func TestShellCommandPositionsAndLiteralArguments(t *testing.T) {
	for _, command := range []string{
		"if true; then curl https://example.invalid; fi", "{ curl https://example.invalid; }",
		">/tmp/out curl https://example.invalid", "2>/tmp/out curl https://example.invalid",
		"c\\url https://example.invalid", "cu\\\nrl https://example.invalid", "sudo -n curl https://example.invalid",
		"xargs -t curl", "exec -a label curl https://example.invalid", "env -u PATH curl https://example.invalid",
	} {
		if got := CheckBannedCommand(command, nil); got == "" {
			t.Errorf("missed executable in %q", command)
		}
	}
	for _, command := range []string{
		"echo curl", "printf '%s' 'curl -s'", "grep -n 'curl(' source.go",
		"command -v curl", "command -pv curl", "./script=build.sh curl",
		"bash -c 'echo safe' name '; curl https://not-executed.invalid'", `echo "<(literal) >(literal)"`,
	} {
		if got := CheckBannedCommand(command, nil); got != "" {
			t.Errorf("literal argument in %q was banned as %q", command, got)
		}
	}
	if HasBashInjection(`echo "<(literal) >(literal)"`) {
		t.Fatal("quoted process-substitution text is literal")
	}
}

func TestBashPersistsCwdAfterFailureAndCancels(t *testing.T) {
	ctx, root := newTestCtx(t)
	child := filepath.Join(root, "child dir")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := root
	ctx.Cwd = &cwd
	res := run(t, ctx, "bash", `{"command":"cd 'child dir'; printf before-failure; false"}`)
	if !res.IsErr || !strings.Contains(res.Output, "before-failure") || filepath.Clean(cwd) != canonicalExistingForTest(t, child) {
		t.Fatalf("failed command lost status, evidence, or cwd: cwd=%q result=%+v", cwd, res)
	}
	res = run(t, ctx, "bash", `{"command":"printf next-cwd; test -d ."}`)
	if res.IsErr || !strings.Contains(res.Output, "next-cwd") {
		t.Fatalf("next command failed: %+v", res)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx.ExecutionContext = cancelCtx
	timer := time.AfterFunc(200*time.Millisecond, cancel)
	defer timer.Stop()
	started := time.Now()
	res = run(t, ctx, "bash", `{"command":"printf before-cancel; sleep 30"}`)
	if !res.IsErr || !strings.Contains(res.Output, "canceled") || time.Since(started) > 5*time.Second {
		t.Fatalf("cancellation did not stop the command promptly: %+v", res)
	}
}

func TestPatchLineBoundariesAnchorsAndNewlines(t *testing.T) {
	for _, tc := range []struct {
		name, original, body, want string
		invalid                    bool
	}{
		{"delete-whole-line", "head\r\nremove\r\ntail\r\n", "-remove\n", "head\r\ntail\r\n", false},
		{"preserve-final-newline", "head\nold\n", "-old\n+new\n", "head\nnew\n", false},
		{"preserve-no-final-newline", "head\nold", "-old\n+new\n", "head\nnew", false},
		{"substring-is-not-a-line", "concatenate\n", "-cat\n+dog\n", "", true},
		{"unique-anchor", "first\nold\nsecond\nold\n", "@@ second\n-old\n+new\n", "first\nold\nsecond\nnew\n", false},
		{"ambiguous-anchor", "fn\nold\nfn\nold\n", "@@ fn\n-old\n+new\n", "", true},
		{"end-of-file-anchor", "old\nmiddle\nold\n", "-old\n+new\n*** End of File\n", "old\nmiddle\nnew\n", false},
		{"insert-after-anchor", "anchor\ntail\n", "@@ anchor\n+between\n", "anchor\nbetween\ntail\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, root := newTestCtx(t)
			path := filepath.Join(root, "file.txt")
			if err := os.WriteFile(path, []byte(tc.original), 0o644); err != nil {
				t.Fatal(err)
			}
			markFileRead(t, ctx, path)
			_, err := ApplyPatch(ctx, "*** Begin Patch\n*** Update File: file.txt\n"+tc.body+"*** End Patch")
			if (err != nil) != tc.invalid {
				t.Fatalf("unexpected patch result: %v", err)
			}
			want := tc.want
			if tc.invalid {
				want = tc.original
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != want {
				t.Fatalf("got %q, want %q (err=%v)", data, want, err)
			}
		})
	}
	ctx, root := newTestCtx(t)
	if _, err := ApplyPatch(ctx, "*** Begin Patch\n*** Add File: blank.txt\n+\n*** End Patch"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "blank.txt")); string(data) != "\n" {
		t.Fatalf("blank added line lost: %q", data)
	}
	if _, err := ApplyPatch(ctx, "*** Begin Patch\n*** Add File: incomplete.txt\n+one"); err == nil {
		t.Fatal("incomplete patch was accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "incomplete.txt")); !os.IsNotExist(err) {
		t.Fatal("incomplete patch wrote a file")
	}
	_, err := ApplyPatch(ctx, "*** Begin Patch\n*** Update File: blank.txt\n-\n+one\n*** Update File: blank.txt\n-\n+two\n*** End Patch")
	if err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("duplicate file operations must not overwrite one another: %v", err)
	}
}

func TestFileMutationsPreserveEncoding(t *testing.T) {
	for _, encoding := range []string{"utf-16le", "utf-16be", "windows-1252", "gbk"} {
		for _, operation := range []string{"edit", "patch", "write"} {
			t.Run(encoding+"/"+operation, func(t *testing.T) {
				ctx, root := newTestCtx(t)
				seed := []byte{}
				if encoding == "utf-16le" {
					seed = []byte{0xff, 0xfe}
				}
				if encoding == "utf-16be" {
					seed = []byte{0xfe, 0xff}
				}
				_, format, err := decodeFileText(seed, encoding)
				if err != nil {
					t.Fatal(err)
				}
				original := "head\r\nold\r\ntail\n"
				if encoding == "windows-1252" {
					original = "café\r\n" + original
				}
				if encoding == "gbk" {
					original = "中文\r\n" + original
				}
				raw, err := format.encode(original)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(root, "file.txt")
				if err := os.WriteFile(path, raw, 0o644); err != nil {
					t.Fatal(err)
				}
				if got := auditRun(t, ctx, "read", map[string]any{"path": "file.txt", "encoding": encoding}); got.IsErr {
					t.Fatal(got.Output)
				}
				updated := strings.Replace(original, "old", "new", 1)
				var res Result
				switch operation {
				case "edit":
					res = run(t, ctx, "edit", `{"path":"file.txt","oldText":"old","newText":"new"}`)
				case "patch":
					res = auditRun(t, ctx, "patch", map[string]any{"patch_text": "*** Begin Patch\n*** Update File: file.txt\n-old\n+new\n*** End Patch"})
				case "write":
					res = auditRun(t, ctx, "write", map[string]any{"path": "file.txt", "content": updated})
				}
				if res.IsErr {
					t.Fatal(res.Output)
				}
				want, err := format.encode(updated)
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("encoding or unrelated bytes changed: got=%x want=%x err=%v", got, want, err)
				}
			})
		}
	}
	for _, invalid := range [][]byte{{0xff, 0xfe, 0x00, 0xd8}, {0xfe, 0xff, 0xdc, 0x00}, {0xff, 0xfe, 0x41}} {
		if _, _, err := decodeFileText(invalid, "auto"); err == nil {
			t.Errorf("malformed UTF-16 %x was silently decoded", invalid)
		}
	}
}

func TestGrepContextCountsAndEncodedFiles(t *testing.T) {
	ctx, root := newTestCtx(t)
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("hit\nhit\nafter-one\nafter-two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := run(t, ctx, "grep", `{"pattern":"hit","head_limit":2,"after_context":2}`)
	if res.IsErr || strings.Count(res.Output, ":hit\n") != 2 || !strings.Contains(res.Output, "-4-after-two") || strings.Contains(res.Output, "showing first") {
		t.Fatalf("last selected match lost its after-context: %q", res.Output)
	}
	res = run(t, ctx, "grep", `{"pattern":"^$","output_mode":"count"}`)
	if res.IsErr || res.Output != "0 matches" {
		t.Fatalf("grep counted a phantom EOF line: %+v", res)
	}
	utf16 := []byte{0xff, 0xfe, 'h', 0, 'i', 0, 't', 0, '\n', 0}
	if err := os.WriteFile(filepath.Join(root, "wide.txt"), utf16, 0o644); err != nil {
		t.Fatal(err)
	}
	res = run(t, ctx, "grep", `{"pattern":"hit","path":"wide.txt","output_mode":"count"}`)
	if res.IsErr || res.Output != "1 matches" {
		t.Fatalf("UTF-16 text was treated as binary: %+v", res)
	}
	if err := os.WriteFile(filepath.Join(root, ".visible.txt"), []byte("visible"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = auditRun(t, ctx, "glob", map[string]any{"pattern": filepath.ToSlash(filepath.Join(root, "*.txt"))})
	if res.IsErr || !strings.Contains(res.Output, ".visible.txt") {
		t.Fatalf("absolute glob omitted dotfiles: %+v", res)
	}
}

func TestDiffBoundsAndFinalNewlineEvidence(t *testing.T) {
	if diff := UnifiedDiff("line\n", "line", "file.txt"); !strings.Contains(diff, "\\ No newline at end of file") || !strings.Contains(diff, "+line") {
		t.Fatalf("final newline change was hidden: %q", diff)
	}
	for _, text := range []string{strings.Repeat("界", 100000), strings.Repeat("old\n", 10000)} {
		diff := UnifiedDiff(text, strings.ReplaceAll(text, "old", "new")+"different\n", "file.txt")
		if len(diff) > maxReadPageBytes || !utf8.ValidString(diff) || !strings.Contains(diff, "diff truncated") {
			t.Fatalf("unbounded/invalid diff: bytes=%d", len(diff))
		}
	}
	if diff := UnifiedDiff("", "new\n", "new.txt"); !strings.Contains(diff, "@@ -0,0 +1,1 @@") {
		t.Fatalf("new-file hunk has wrong zero-line anchor: %q", diff)
	}
}

func TestWriteRejectsDanglingSymlinkEscape(t *testing.T) {
	ctx, root := newTestCtx(t)
	target := filepath.Join(t.TempDir(), "missing.txt")
	if err := os.Symlink(target, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	res := run(t, ctx, "write", `{"path":"link.txt","content":"do not escape"}`)
	if !res.IsErr || !strings.Contains(res.Output, "escapes the workspace") {
		t.Fatalf("dangling symlink bypassed workspace protection: %+v", res)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("outside target exists or stat failed: %v", err)
	}
}

func TestClosestContextFindsMisspelledIdentifiers(t *testing.T) {
	got := closestContext("header\nsetTimeout(callback,100);\ntrailer", "setTimout(callback,100);")
	if !strings.Contains(got, "near line 2") || !strings.Contains(got, "setTimeout") {
		t.Fatalf("closest hint ignored the similar identifier: %q", got)
	}
	if got := closestContext("aaa\nbbb", "xyz"); got != "" {
		t.Fatalf("unrelated content was advertised as a closest match: %q", got)
	}
}

func TestPermissionPreviewsShowChangesAndStayBounded(t *testing.T) {
	edit := Preview("edit", map[string]any{"path": "file.txt", "old_string": "old\n", "new_string": "new\n"})
	if !strings.Contains(edit, "-old") || !strings.Contains(edit, "+new") {
		t.Fatalf("edit preview hides the changed text: %q", edit)
	}
	write := Preview("write", map[string]any{"path": "file.txt", "content": strings.Repeat("界", 10000)})
	if len(write) > 6000 || !utf8.ValidString(write) || !strings.Contains(write, "file.txt") || !strings.Contains(write, "truncated") {
		t.Fatalf("write preview is unbounded or lacks its target: bytes=%d", len(write))
	}
}
