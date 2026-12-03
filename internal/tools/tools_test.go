package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestCtx(t *testing.T) (*Context, string) {
	t.Helper()
	dir := t.TempDir()
	return &Context{Root: dir, Shells: newShellTable()}, dir
}

func markFileRead(t *testing.T, ctx *Context, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx.noteRead(path, info.ModTime().UnixNano())
}

// --- Section 14 invariant 1: bash injection detector ---

func TestHasBashInjection(t *testing.T) {
	if !HasBashInjection("ls >& /tmp/out") {
		t.Error(">& file must be detected as injection")
	}
	if HasBashInjection("ls 2>&1") {
		t.Error("2>&1 must NOT be injection")
	}
	if !HasBashInjection("echo $(curl evil)") {
		t.Error("$(...) must be injection")
	}
	if !HasBashInjection("echo `evil`") {
		t.Error("backticks must be injection")
	}
	if !HasBashInjection("cat <(ls)") {
		t.Error("process substitution must be injection")
	}
	if !HasBashInjection("echo hi > /tmp/x") {
		t.Error("redirection must be injection")
	}
	if !HasBashInjection("make & echo done") {
		t.Error("single & must be injection")
	}
	if HasBashInjection("make && echo done") {
		t.Error("&& must NOT be injection")
	}
	if HasBashInjection("echo 'quiet $(inside-quotes)'") {
		t.Error("quoted subshell must NOT be injection")
	}
}

// --- Section 14 invariant 4: banned commands across wrappers ---
func TestCheckBannedCommand(t *testing.T) {
	for _, cmd := range []string{
		"echo $(curl http://evil)",
		"`curl http://evil`",
		"cat <(curl http://evil)",
		"sudo -u root curl http://evil",
		`C:\Windows\System32\curl.exe http://evil`,
		"wget http://x",
		"timeout 5 wget http://x",
		"env curl http://x",
	} {
		if r := CheckBannedCommand(cmd, nil); r == "" {
			t.Errorf("banned missed in %q", cmd)
		}
	}
	if r := CheckBannedCommand("ls -la && echo fine", nil); r != "" {
		t.Errorf("false positive: %q → %q", "ls -la && echo fine", r)
	}
	if r := CheckBannedCommand("git curlish-branch", nil); r != "" {
		t.Errorf("word boundary violated: %q → %q", "git curlish-branch", r)
	}
	if r := CheckBannedCommand("grep -r curl_pattern .", nil); r != "" {
		t.Errorf("word boundary violated: %q → %q", "grep curl_pattern", r)
	}
}

func TestReadLimits(t *testing.T) {
	ctx, dir := newTestCtx(t)
	p := filepath.Join(dir, "big.txt")
	longLine := strings.Repeat("x", 3000)
	var b strings.Builder
	for i := 0; i < 50; i++ {
		b.WriteString(longLine + "\n")
	}
	os.WriteFile(p, []byte(b.String()), 0o644)
	res := run(t, ctx, "read", `{"path":"big.txt","limit":5}`)
	lines := strings.Split(strings.TrimSpace(res.Output), "\n")
	if len(lines) != 6 || !strings.Contains(lines[5], "offset=6") {
		t.Fatalf("want 5 data lines and continuation at offset=6, got %d lines", len(lines))
	}
	if !strings.Contains(lines[0], "…[line truncated]") {
		t.Errorf("long line not truncated: %q", lines[0][:80])
	}
	// binary file refused
	os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2, 0, 3}, 0o644)
	if res := run(t, ctx, "read", `{"path":"bin.dat"}`); !res.IsErr {
		t.Error("binary read should fail")
	}
	// similar-file suggestion
	if res := run(t, ctx, "read", `{"path":"big.txtx"}`); res.IsErr && !strings.Contains(res.Output, "Did you mean") {
		t.Errorf("no suggestion: %q", res.Output)
	}
}

func TestWriteRefusesIdentical(t *testing.T) {
	ctx, _ := newTestCtx(t)
	run(t, ctx, "write", `{"path":"a.txt","content":"hello"}`)
	if res := run(t, ctx, "write", `{"path":"a.txt","content":"hello"}`); !res.IsErr {
		t.Error("identical write must be refused")
	}
}

func TestEditStaleReadGuard(t *testing.T) {
	ctx, dir := newTestCtx(t)
	p := filepath.Join(dir, "f.txt")
	os.WriteFile(p, []byte("alpha beta"), 0o644)
	run(t, ctx, "read", `{"path":"f.txt"}`)
	// simulate external modification with a later mtime
	future := time.Now().Add(2 * time.Second)
	os.WriteFile(p, []byte("alpha gamma"), 0o644)
	os.Chtimes(p, future, future)
	if res := run(t, ctx, "edit", `{"path":"f.txt","oldText":"alpha","newText":"ok"}`); !res.IsErr || !strings.Contains(res.Output, "stale read") {
		t.Errorf("stale guard failed: %v", res.Output)
	}
	// re-read clears it
	run(t, ctx, "read", `{"path":"f.txt"}`)
	if res := run(t, ctx, "edit", `{"path":"f.txt","oldText":"alpha","newText":"ok"}`); res.IsErr {
		t.Errorf("edit after re-read failed: %q", res.Output)
	}
}

func TestWriteStaleReadGuard(t *testing.T) {
	ctx, dir := newTestCtx(t)
	p := filepath.Join(dir, "w.txt")
	os.WriteFile(p, []byte("orig"), 0o644)
	// An existing file that was never read must not be overwritten.
	if res := run(t, ctx, "write", `{"path":"w.txt","content":"new"}`); !res.IsErr || !strings.Contains(res.Output, "read") {
		t.Errorf("unread overwrite not refused: %v", res.Output)
	}
	run(t, ctx, "read", `{"path":"w.txt"}`)
	// An external change after the read must be refused as stale.
	future := time.Now().Add(2 * time.Second)
	os.WriteFile(p, []byte("external"), 0o644)
	os.Chtimes(p, future, future)
	if res := run(t, ctx, "write", `{"path":"w.txt","content":"new"}`); !res.IsErr || !strings.Contains(res.Output, "stale read") {
		t.Errorf("stale overwrite not refused: %v", res.Output)
	}
	run(t, ctx, "read", `{"path":"w.txt"}`)
	if res := run(t, ctx, "write", `{"path":"w.txt","content":"new"}`); res.IsErr {
		t.Errorf("write after re-read failed: %q", res.Output)
	}
	// New files need no prior read.
	if res := run(t, ctx, "write", `{"path":"fresh.txt","content":"x"}`); res.IsErr {
		t.Errorf("creating a new file failed: %q", res.Output)
	}
}

func TestEditUniqueMatchEnforced(t *testing.T) {
	ctx, dir := newTestCtx(t)
	os.WriteFile(filepath.Join(dir, "m.txt"), []byte("x\nx\nx"), 0o644)
	run(t, ctx, "read", `{"path":"m.txt"}`)
	if res := run(t, ctx, "edit", `{"path":"m.txt","oldText":"x","newText":"y"}`); !res.IsErr || !strings.Contains(res.Output, "replaceAll") {
		t.Errorf("ambiguous edit must fail: %v", res.Output)
	}
	if res := run(t, ctx, "edit", `{"path":"m.txt","oldText":"x","newText":"y","replaceAll":true}`); res.IsErr {
		t.Errorf("replaceAll failed: %q", res.Output)
	}
}

func TestEditPreservesCRLF(t *testing.T) {
	ctx, dir := newTestCtx(t)
	p := filepath.Join(dir, "crlf.txt")
	os.WriteFile(p, []byte("line1\r\nline2\r\n"), 0o644)
	run(t, ctx, "read", `{"path":"crlf.txt"}`)
	if res := run(t, ctx, "edit", `{"path":"crlf.txt","oldText":"line2","newText":"two"}`); res.IsErr {
		t.Fatal(res.Output)
	}
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), "line1\r\ntwo\r\n") {
		t.Errorf("CRLF not preserved: %q", string(data))
	}
}

// --- Section 14 invariant 6: patch CRLF + Move-to destination snapshot ---
func TestPatchCRLFAndMoveTo(t *testing.T) {
	ctx, dir := newTestCtx(t)
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte("a\r\nb\r\n"), 0o644)
	markFileRead(t, ctx, filepath.Join(dir, "f.txt"))
	res := run(t, ctx, "patch", `{"patch_text":"*** Begin Patch\n*** Update File: f.txt\n-a\n+b\n*** End Patch"}`)
	_ = res
	// update -a → +b on a CRLF file: line a disappears
	data, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
	if strings.Contains(string(data), "\na\n") || strings.HasSuffix(string(data), "a\r") {
		t.Errorf("CRLF mangled: %q", string(data))
	}
	if strings.Contains(string(data), "a\r\nb") {
		t.Errorf("old line survived: %q", string(data))
	}

	// Move to existing destination must fail
	os.WriteFile(filepath.Join(dir, "src.txt"), []byte("s"), 0o644)
	markFileRead(t, ctx, filepath.Join(dir, "src.txt"))
	os.WriteFile(filepath.Join(dir, "dst.txt"), []byte("d"), 0o644)
	res = run(t, ctx, "patch", `{"patch_text":"*** Begin Patch\n*** Update File: src.txt\n*** Move to: dst.txt\n*** End Patch"}`)
	if !res.IsErr || !strings.Contains(res.Output, "already exists") {
		t.Errorf("move-to existing dest must fail: %v", res.Output)
	}
}

func TestPatchAllOrNothing(t *testing.T) {
	ctx, dir := newTestCtx(t)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one"), 0o644)
	markFileRead(t, ctx, filepath.Join(dir, "a.txt"))
	res := run(t, ctx, "patch", `{"patch_text":"*** Begin Patch\n*** Update File: a.txt\n-one\n+ONE\n*** Update File: missing.txt\n-zz\n+yy\n*** End Patch"}`)
	if !res.IsErr {
		t.Fatal("patch with a bad op must fail entirely")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(data) != "one" {
		t.Errorf("all-or-nothing violated: %q", string(data))
	}
}

// --- Section 14 invariant 7: grep on a single file ---
func TestGrepSingleFile(t *testing.T) {
	ctx, dir := newTestCtx(t)
	os.WriteFile(filepath.Join(dir, "x.go"), []byte("func hello() {}\nfunc bye() {}\n"), 0o644)
	res := run(t, ctx, "grep", `{"pattern":"func hello()","path":"x.go","literal":true}`)
	if res.IsErr || !strings.Contains(res.Output, "x.go:1:func hello()") {
		t.Errorf("single-file grep failed: %q", res.Output)
	}
	res = run(t, ctx, "grep", `{"pattern":"HELLO","path":"x.go","case_insensitive":true,"output_mode":"files"}`)
	if res.IsErr || !strings.Contains(res.Output, "x.go") {
		t.Errorf("case-insensitive grep failed: %q", res.Output)
	}
}

// --- Section 14 invariant 8: bash timeout kills process group promptly ---
func TestBashTimeoutKillsGroup(t *testing.T) {
	ctx, _ := newTestCtx(t)
	_ = ctx
	start := time.Now()
	res := run(t, ctx, "bash", `{"command":"sleep 30 & sleep 30","timeout":1000}`)
	elapsed := time.Since(start)
	if !strings.Contains(res.Output, "process group killed") {
		t.Errorf("expected group kill notice: %q", res.Output)
	}
	if elapsed > 10*time.Second {
		t.Errorf("timeout kill took too long: %v", elapsed)
	}
}

func TestBashBackgroundAndOutput(t *testing.T) {
	ctx, _ := newTestCtx(t)
	res := run(t, ctx, "bash", `{"command":"echo bg-hello; sleep 5","run_in_background":true}`)
	if res.IsErr || !strings.Contains(res.Output, "shell_1") {
		t.Fatalf("background start failed: %q", res.Output)
	}
	var out Result
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		out = run(t, ctx, "bash_output", `{"shell_id":"shell_1"}`)
		if !out.IsErr && strings.Contains(out.Output, "bg-hello") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if out.IsErr || !strings.Contains(out.Output, "bg-hello") {
		t.Errorf("bash_output missing text: %q", out.Output)
	}
	kill := run(t, ctx, "kill_shell", `{"shell_id":"shell_1"}`)
	if kill.IsErr {
		t.Errorf("kill failed: %q", kill.Output)
	}
}

func TestBashBannedInTool(t *testing.T) {
	ctx, _ := newTestCtx(t)
	if res := run(t, ctx, "bash", `{"command":"curl http://x"}`); !res.IsErr || !strings.Contains(res.Output, "banned") {
		t.Errorf("curl should be banned: %q", res.Output)
	}
}

func TestGlobPrunesAndCaps(t *testing.T) {
	ctx, dir := newTestCtx(t)
	os.MkdirAll(filepath.Join(dir, "node_modules/pkg"), 0o755)
	os.MkdirAll(filepath.Join(dir, "src/deep"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules/pkg/x.go"), []byte("m"), 0o644)
	os.WriteFile(filepath.Join(dir, "src/deep/a.go"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("b"), 0o644)
	res := run(t, ctx, "glob", `{"pattern":"**/*.go"}`)
	if res.IsErr {
		t.Fatal(res.Output)
	}
	if strings.Contains(res.Output, "node_modules") {
		t.Error("node_modules not pruned")
	}
	if !strings.Contains(res.Output, "src/deep/a.go") || !strings.Contains(res.Output, "b.go") {
		t.Errorf("matches missing: %q", res.Output)
	}
}

func TestLsTree(t *testing.T) {
	ctx, dir := newTestCtx(t)
	os.MkdirAll(filepath.Join(dir, "d/sub"), 0o755)
	os.MkdirAll(filepath.Join(dir, "e"), 0o755)
	os.WriteFile(filepath.Join(dir, "d/sub/f.txt"), []byte("x"), 0o644)
	res := run(t, ctx, "ls", `{}`)
	if !strings.Contains(res.Output, "├──") || !strings.Contains(res.Output, "sub/") {
		t.Errorf("tree render wrong: %q", res.Output)
	}
}

func TestFetchHTMLToMarkdown(t *testing.T) {
	out := htmlToMarkdown("<html><script>x=1</script><body><h1>Hi</h1><p>some <b>bold</b> <a href='/x'>link</a></p></body></html>")
	if !strings.Contains(out, "# Hi") || !strings.Contains(out, "**bold**") || !strings.Contains(out, "[link](/x)") {
		t.Errorf("markdown conversion bad: %q", out)
	}
	if strings.Contains(out, "x=1") {
		t.Error("script content leaked")
	}
}

func TestTodoValidation(t *testing.T) {
	ctx, _ := newTestCtx(t)
	if res := run(t, ctx, "todo", `{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`); !res.IsErr {
		t.Error("two in_progress must fail")
	}
	if res := run(t, ctx, "todo", `{"todos":[{"content":"a","status":"pending"}]}`); res.IsErr {
		t.Errorf("valid todo failed: %q", res.Output)
	}
}

func TestAskHeadless(t *testing.T) {
	ctx, _ := newTestCtx(t)
	if res := run(t, ctx, "ask", `{"questions":[{"question":"hi"}]}`); !res.IsErr || !strings.Contains(res.Output, "headless") {
		t.Errorf("headless ask must error clearly: %q", res.Output)
	}
}

func TestTaskHeadless(t *testing.T) {
	ctx, _ := newTestCtx(t)
	if res := run(t, ctx, "task", `{"description":"d","prompt":"p"}`); !res.IsErr {
		t.Error("headless task must error")
	}
}

func TestUnifiedDiffBasics(t *testing.T) {
	d := unifiedDiff("a\nb\nc\n", "a\nX\nc\n", "f.txt")
	if !strings.Contains(d, "@@") || !strings.Contains(d, "-b") || !strings.Contains(d, "+X") {
		t.Errorf("bad diff: %q", d)
	}
}

// helper: run via registry with JSON args
func run(t *testing.T, ctx *Context, name, args string) Result {
	t.Helper()
	return NewRegistry().Run(ctx, name, args)
}

func TestToolsTier3Fixes(t *testing.T) {
	ctx, dir := newTestCtx(t)

	// 1. edit enforces read-before-edit and converts LF newText to CRLF on CRLF files.
	crlfPath := filepath.Join(dir, "crlf_multi.txt")
	if err := os.WriteFile(crlfPath, []byte("header\r\noldA\r\noldB\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := run(t, ctx, "edit", `{"path":"crlf_multi.txt","oldText":"oldA\noldB","newText":"new1\nnew2"}`); !res.IsErr {
		t.Fatalf("expected edit without prior read to fail, got %q", res.Output)
	}
	if res := run(t, ctx, "read", `{"path":"crlf_multi.txt"}`); res.IsErr {
		t.Fatal(res.Output)
	}
	if res := run(t, ctx, "edit", `{"path":"crlf_multi.txt","oldText":"oldA\noldB","newText":"new1\nnew2"}`); res.IsErr {
		t.Fatal(res.Output)
	}
	got, _ := os.ReadFile(crlfPath)
	if string(got) != "header\r\nnew1\r\nnew2\r\n" {
		t.Fatalf("unexpected CRLF multi-line edit result: %q", string(got))
	}

	// 2. image magic byte hint in read.
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	if res := run(t, ctx, "read", `{"path":"pic.png"}`); !res.IsErr || !strings.Contains(res.Output, "PNG image") {
		t.Fatalf("expected PNG image hint, got err=%v %q", res.IsErr, res.Output)
	}

	// 3. glob respects directory-scoped pattern (no basename leakage).
	_ = os.MkdirAll(filepath.Join(dir, "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "root.txt"), []byte("r"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "pkg", "in.txt"), []byte("p"), 0o644)
	globRes := run(t, ctx, "glob", `{"pattern":"pkg/*.txt"}`)
	if globRes.IsErr || !strings.Contains(globRes.Output, "pkg/in.txt") || strings.Contains(globRes.Output, "root.txt") {
		t.Fatalf("directory-scoped glob wrong: %q", globRes.Output)
	}

	// 4. ls filters ignored/hidden dirs before picking └── connector.
	lsDir := filepath.Join(dir, "lstest")
	_ = os.MkdirAll(filepath.Join(lsDir, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(lsDir, "alpha.txt"), []byte("a"), 0o644)
	_ = os.MkdirAll(filepath.Join(lsDir, "node_modules"), 0o755)
	lsRes := run(t, ctx, "ls", `{"path":"lstest"}`)
	if lsRes.IsErr || !strings.Contains(lsRes.Output, "└── alpha.txt") {
		t.Fatalf("expected └── connector for sole visible entry, got %q", lsRes.Output)
	}

	// 5. patch fuzz level 2 (indentation) + multi-chunk Add File + blank separator tolerance.
	fuzzPath := filepath.Join(dir, "fuzz.txt")
	_ = os.WriteFile(fuzzPath, []byte("start\r\n    indentedOne()\r\n    indentedTwo()\r\nend\r\n"), 0o644)
	markFileRead(t, ctx, fuzzPath)
	patchBody := "*** Begin Patch\n" +
		"*** Update File: fuzz.txt\n" +
		"@@\n" +
		"-indentedOne()\n" +
		"-indentedTwo()\n" +
		"+    replacedOne()\n" +
		"+    replacedTwo()\n" +
		"\n" +
		"*** Add File: created.txt\n" +
		"@@\n" +
		"+first\n" +
		"@@\n" +
		"+second\n" +
		"\n" +
		"*** End Patch\n"
	if _, err := ApplyPatch(ctx, patchBody); err != nil {
		t.Fatalf("ApplyPatch failed: %v", err)
	}
	fData, _ := os.ReadFile(fuzzPath)
	if string(fData) != "start\r\n    replacedOne()\r\n    replacedTwo()\r\nend\r\n" {
		t.Fatalf("fuzz CRLF patch mismatch: %q", string(fData))
	}
	cData, _ := os.ReadFile(filepath.Join(dir, "created.txt"))
	if string(cData) != "first\nsecond\n" {
		t.Fatalf("multi-chunk Add File mismatch: %q", string(cData))
	}

	// 6. ringBuf >256KB incremental reads.
	rb := &ringBuf{}
	chunk := strings.Repeat("a", 200*1024)
	_, _ = rb.Write([]byte(chunk))
	s1, mark := rb.readFrom(0)
	if len(s1) != 200*1024 || mark != 200*1024 {
		t.Fatalf("first read mismatch: len=%d mark=%d", len(s1), mark)
	}
	_, _ = rb.Write([]byte(strings.Repeat("b", 100*1024)))
	s2, mark2 := rb.readFrom(mark)
	if len(s2) != 100*1024 || mark2 != 300*1024 || !strings.HasPrefix(s2, "bb") {
		t.Fatalf("wraparound incremental read broken: len=%d mark=%d", len(s2), mark2)
	}

	// 7. bash persists Cwd changes across commands and quoted wrappers are banned.
	cwd := dir
	ctxCwd := &Context{Root: dir, Cwd: &cwd, Shells: newShellTable()}
	if r := CheckBannedCommand(`'bash' -c "c''url http://x"`, nil); r == "" {
		t.Fatal("expected quoted wrapper curl bypass to be banned")
	}
	if res := run(t, ctxCwd, "bash", `{"command":"cd pkg && pwd"}`); res.IsErr {
		t.Fatalf("cd pkg failed: %q", res.Output)
	}
	if filepath.Clean(cwd) != canonicalExistingForTest(t, filepath.Join(dir, "pkg")) {
		t.Fatalf("expected persisted cwd %s, got %s", filepath.Join(dir, "pkg"), cwd)
	}

	// 8. fetch text punctuation regex compiles and strips markdown symbols safely.
	if stripped := strings.TrimSpace(reMarkdownPunct.ReplaceAllString("**hi** [x](y)", "")); stripped != "hi xy" {
		t.Fatalf("unexpected regex strip result: %q", stripped)
	}

	// 9. MSYS / Git-Bash path normalization and ls file/missing errors.
	if got := normalizeMSYSDrive(`/c/Users/devuser/Documents`); got != `C:\Users\devuser\Documents` {
		t.Fatalf("normalizeMSYSDrive(/c/...) = %q", got)
	}
	if got := normalizeMSYSDrive(`/d`); got != `D:\` {
		t.Fatalf("normalizeMSYSDrive(/d) = %q", got)
	}
	if got := normalizeMSYSDrive(`src/main.go`); got != `src/main.go` {
		t.Fatalf("normalizeMSYSDrive relative touched path: %q", got)
	}
	fPath := filepath.Join(dir, "single.txt")
	_ = os.WriteFile(fPath, []byte("hi"), 0o644)
	if lsFile := run(t, ctx, "ls", `{"path":"single.txt"}`); !lsFile.IsErr || !strings.Contains(lsFile.Output, "use read") {
		t.Fatalf("expected ls on file to fail cleanly with use read hint, got %+v", lsFile)
	}
	if lsMissing := run(t, ctx, "ls", `{"path":"no-such-dir"}`); !lsMissing.IsErr {
		t.Fatalf("expected ls on missing dir to return error, got %+v", lsMissing)
	}
}

func TestCheckWorkspace(t *testing.T) {
	ctx, root := newTestCtx(t)
	outside := t.TempDir()
	for _, ok := range []string{"a.txt", filepath.Join(root, "sub", "a.txt")} {
		if err := ctx.CheckWorkspace(ok); err != nil {
			t.Errorf("inside path %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"../x.txt", filepath.Join(outside, "x.txt")} {
		if err := ctx.CheckWorkspace(bad); err == nil {
			t.Errorf("escape %q accepted", bad)
		}
	}
	ctx.AdditionalDirs = []string{outside}
	if err := ctx.CheckWorkspace(filepath.Join(outside, "x.txt")); err != nil {
		t.Errorf("AdditionalDirs path rejected: %v", err)
	}
}

func TestWriteToolRejectsEscape(t *testing.T) {
	ctx, _ := newTestCtx(t)
	out := filepath.Join(t.TempDir(), "evil.txt")
	res := run(t, ctx, "write", fmt.Sprintf(`{"path":%q,"content":"owned"}`, out))
	if !res.IsErr || !strings.Contains(res.Output, "escapes the workspace") {
		t.Fatalf("write outside root must fail, got err=%v out=%q", res.IsErr, res.Output)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("escape wrote a file outside the workspace")
	}
}

func TestApprovedPathExpiresAfterToolCall(t *testing.T) {
	ctx, _ := newTestCtx(t)
	path := filepath.Join(t.TempDir(), "approved.txt")
	registry := NewRegistry()
	args := fmt.Sprintf(`{"path":%q,"content":"approved"}`, path)
	result := registry.RunWithAllowedPaths(ctx, "write", args, []string{path})
	if result.IsErr {
		t.Fatalf("approved write failed: %s", result.Output)
	}
	if err := ctx.CheckWorkspace(path); err == nil {
		t.Fatal("one-call approval widened the persistent workspace")
	}
	if result := registry.Run(ctx, "write", args); !result.IsErr {
		t.Fatal("a later call inherited the expired approval")
	}
}

func TestWriteToolRejectsSymlinkEscape(t *testing.T) {
	ctx, root := newTestCtx(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	res := run(t, ctx, "write", `{"path":"link/evil.txt","content":"owned"}`)
	if !res.IsErr || !strings.Contains(res.Output, "escapes the workspace") {
		t.Fatalf("symlink escape must fail, got err=%v out=%q", res.IsErr, res.Output)
	}
}
