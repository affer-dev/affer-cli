package rsi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/harness"
	"github.com/affer-dev/affer/internal/schema"
)

func seedLoopTestLedger(t *testing.T, dir string) (*Ledger, []SIMEntry) {
	t.Helper()
	ledger, err := OpenLedger(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ledger.Upsert([]Signal{
		{
			EvidenceID:   "ev-gem-json-1",
			SessionID:    "sess-1",
			Model:        "gemini/gemini-4-hydrogen",
			ModelFamily:  "gemini",
			Class:        FailureInvalidToolArgs,
			Tool:         "ls",
			Signature:    "invalid_json_args:ls",
			Summary:      "model emitted invalid JSON arguments for ls",
			TraceExcerpt: `user: show repo | fail: ls raw={"path":"package.json"}{"path":"README.md"}`,
			TargetLayer:  "tool_schema",
			Hypothesis:   "Emit single JSON object",
			Timestamp:    1000,
		},
		{
			EvidenceID:   "ev-ls-file-1",
			SessionID:    "sess-2",
			Model:        "openrouter/eval-model",
			ModelFamily:  "openrouter",
			Class:        FailureToolError,
			Tool:         "ls",
			Signature:    "<path> is a file (use read)",
			Summary:      "Tool call returned an execution error",
			TraceExcerpt: "user: check file | fail: ls: main.go is a file (use read)",
			TargetLayer:  "prompt",
			Hypothesis:   "Use ls on directories only",
			Timestamp:    2000,
		},
		{
			EvidenceID:   "ev-plan-1",
			SessionID:    "sess-3",
			Model:        "openrouter/eval-model",
			ModelFamily:  "openrouter",
			Class:        FailurePlanModeDenial,
			Tool:         "bash",
			Signature:    "[permission denied]: plan mode denies mutating tools",
			Summary:      "Plan mode or parallel round blocked tool execution",
			TargetLayer:  "permissions",
			Hypothesis:   "Avoid bash in plan mode",
			Timestamp:    3000,
		},
		{
			EvidenceID:   "ev-loop-1",
			SessionID:    "sess-4",
			Model:        "openrouter/eval-model",
			ModelFamily:  "openrouter",
			Class:        FailureToolLoop,
			Tool:         "edit",
			Signature:    "consecutive_tool_errors:edit",
			Summary:      "edit failed 3+ consecutive times",
			TargetLayer:  "harness_loop",
			Hypothesis:   "Stop retrying identical edits",
			Timestamp:    4000,
		},
	})
	if err := ledger.Save(); err != nil {
		t.Fatal(err)
	}
	return ledger, ledger.Entries(FilterOptions{})
}

func TestGenerateProposalRoutesByClassAndFamily(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	projectDir := filepath.Join(tmp, "project")
	ledger, entries := seedLoopTestLedger(t, tmp)
	if len(entries) != 4 {
		t.Fatalf("expected 4 SIM entries, got %d", len(entries))
	}

	prop, err := GenerateProposal(ledger, ProposeOptions{
		Scope:      "project",
		GlobalDir:  globalDir,
		ProjectDir: projectDir,
		Bounds: ProposalBounds{
			MaxEntries: 4,
			MaxFiles:   4,
		},
	})
	if err != nil {
		t.Fatalf("GenerateProposal failed: %v", err)
	}
	if prop == nil {
		t.Fatal("expected non-nil proposal")
	}

	seenFiles := make(map[string]FilePatch)
	for _, ch := range prop.Changes {
		seenFiles[ch.RelPath] = ch
		if !strings.Contains(ch.Diff, "+++ b/"+ch.RelPath) {
			t.Fatalf("expected unified diff header for %s, got:\n%s", ch.RelPath, ch.Diff)
		}
	}
	for _, want := range []string{"models/gemini.md", "tools.md", "plan.md", "recovery.md"} {
		if _, ok := seenFiles[want]; !ok {
			t.Fatalf("expected patch targeting %s, got %+v", want, seenFiles)
		}
	}
	if !strings.Contains(seenFiles["plan.md"].AfterContent, "PLAN MODE ACTIVE") {
		t.Fatalf("plan.md lost PLAN MODE ACTIVE directive:\n%s", seenFiles["plan.md"].AfterContent)
	}
	if !strings.Contains(seenFiles["models/gemini.md"].AfterContent, "never concatenate JSON blocks") {
		t.Fatalf("expected concatenated-JSON guardrail in models/gemini.md, got:\n%s", seenFiles["models/gemini.md"].AfterContent)
	}

	ps, err := OpenProposals(filepath.Join(tmp, "proposals.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ps.Put(*prop)
	if err := ps.Save(); err != nil {
		t.Fatal(err)
	}

	ps2, err := OpenProposals(filepath.Join(tmp, "proposals.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := ps2.Find(prop.ID[:8])
	if err != nil || loaded.ID != prop.ID {
		t.Fatalf("expected prefix lookup to find %s, got %+v (err=%v)", prop.ID, loaded, err)
	}
}

func TestRunLoopPromotesVerifiedAndConverges(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	projectDir := filepath.Join(tmp, "project")
	ledger, _ := seedLoopTestLedger(t, tmp)
	ps, err := OpenProposals(filepath.Join(tmp, "proposals.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	histPath := filepath.Join(tmp, "eval-history.jsonl")

	baseSpec := harness.Load(globalDir, projectDir)
	rep, err := RunLoop(ledger, ps, LoopOptions{
		Propose: ProposeOptions{
			Scope:      "project",
			GlobalDir:  globalDir,
			ProjectDir: projectDir,
			Bounds:     ProposalBounds{MaxEntries: 4, MaxFiles: 4},
		},
		IncludeSIM:    true,
		HistoryPath:   histPath,
		RecordHistory: true,
		MaxIterations: 2,
	})
	if err != nil {
		t.Fatalf("RunLoop failed: %v", err)
	}
	if rep.PromotedCount != 1 || rep.RollbackCount != 0 || len(rep.Steps) != 1 {
		t.Fatalf("unexpected loop report: %+v", rep)
	}
	if rep.StopReason != "converged" {
		t.Fatalf("expected loop to converge after verifying all open SIM entries, got stopReason=%q", rep.StopReason)
	}
	step := rep.Steps[0]
	if !step.Promoted || step.EvalReport == nil || !step.EvalReport.GatePassed {
		t.Fatalf("expected step promotion with passing eval gate, got %+v", step)
	}
	if step.EvalReport.DeltaPassRate <= 0 || len(step.EvalReport.ImprovedCases) == 0 {
		t.Fatalf("expected positive improvement over baseline, got %+v", step.EvalReport)
	}
	if step.FinalVersion == baseSpec.Version {
		t.Fatalf("expected harness version change after promotion, still %s", step.FinalVersion)
	}

	// All 4 SIM entries should now be verified with the promoted harness version.
	for _, e := range ledger.Entries(FilterOptions{}) {
		if e.Status != StatusVerified {
			t.Fatalf("expected SIM %s status=verified, got %s", e.ID, e.Status)
		}
		if e.HarnessVersion != step.FinalVersion {
			t.Fatalf("expected SIM %s harnessVersion=%s, got %q", e.ID, step.FinalVersion, e.HarnessVersion)
		}
	}

	hist, err := LoadEvalHistory(histPath)
	if err != nil || len(hist) != 1 || hist[0].HarnessVersion != step.FinalVersion {
		t.Fatalf("expected 1 eval history record for %s, got %+v (err=%v)", step.FinalVersion, hist, err)
	}

	// Second loop pass sees zero actionable entries.
	rep2, err := RunLoop(ledger, ps, LoopOptions{
		Propose: ProposeOptions{
			Scope:      "project",
			GlobalDir:  globalDir,
			ProjectDir: projectDir,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep2.StopReason != "no_actionable_sim" || len(rep2.Steps) != 0 {
		t.Fatalf("expected converged no_actionable_sim, got %+v", rep2)
	}
}

func TestApplyDryRunDoesNotMutateWorkspace(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	projectDir := filepath.Join(tmp, "project")
	ledger, _ := seedLoopTestLedger(t, tmp)
	ps, _ := OpenProposals(filepath.Join(tmp, "proposals.jsonl"))
	histPath := filepath.Join(tmp, "eval-history.jsonl")

	prop, err := GenerateProposal(ledger, ProposeOptions{
		Scope:      "project",
		GlobalDir:  globalDir,
		ProjectDir: projectDir,
	})
	if err != nil || prop == nil {
		t.Fatalf("GenerateProposal failed: %v", err)
	}

	res, err := ApplyProposal(ledger, ps, prop, ApplyOptions{
		GlobalDir:     globalDir,
		ProjectDir:    projectDir,
		DryRun:        true,
		HistoryPath:   histPath,
		RecordHistory: true,
	})
	if err != nil {
		t.Fatalf("DryRun ApplyProposal failed: %v", err)
	}
	if !res.DryRun || !res.Promoted || res.EvalReport == nil || !res.EvalReport.GatePassed {
		t.Fatalf("expected passing dry-run result, got %+v", res)
	}
	if _, err := os.Stat(projectDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create %s", projectDir)
	}
	if ps.Count() != 0 {
		t.Fatalf("dry-run should not persist proposal store, got %d", ps.Count())
	}
	for _, e := range ledger.Entries(FilterOptions{}) {
		if e.Status != StatusOpen {
			t.Fatalf("dry-run should leave SIM entry open, got %s", e.Status)
		}
	}
	if _, err := os.Stat(histPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not write eval history")
	}
}

func TestApplyAutoRollbackOnEvalRegressionAndNewFileCleanup(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	projectDir := filepath.Join(tmp, "project")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}

	origTools := "<!-- keep existing comment -->\nPreserve existing core invariant token.\n"
	toolsPath := filepath.Join(projectDir, "tools.md")
	if err := os.WriteFile(toolsPath, []byte(origTools), 0o644); err != nil {
		t.Fatal(err)
	}
	// Custom regression gate expecting "core invariant token" in Tier-1 prompt.
	evalPath := filepath.Join(projectDir, "evals", "regression.json")
	if _, err := ScaffoldEvalFile(evalPath, []EvalCase{{
		ID:             "custom_core_invariant",
		Name:           "Core invariant must stay in tools.md",
		Category:       "custom",
		Source:         "project",
		Model:          "openrouter/eval-model",
		PermissionMode: "bypassPermissions",
		Prompt:         "Check prompt",
		Rounds:         []EvalScriptRound{{Text: "ok", StopReason: schema.StopEndTurn}},
		Expect: EvalExpect{
			CompleteReason:    schema.CompleteDone,
			PromptContains:    []string{"core invariant token"},
			StrictZeroSignals: true,
		},
	}}, true); err != nil {
		t.Fatal(err)
	}

	ledger, entries := seedLoopTestLedger(t, tmp)
	ps, _ := OpenProposals(filepath.Join(tmp, "proposals.jsonl"))
	histPath := filepath.Join(tmp, "eval-history.jsonl")
	baseSpec := harness.Load(globalDir, projectDir)

	// Bad proposal wipes tools.md and creates a brand new models/gemini.md file.
	badProp := &Proposal{
		ID:              "prop_bad_regression",
		CreatedAt:       100,
		UpdatedAt:       100,
		Status:          ProposalPending,
		Scope:           "project",
		TargetDir:       projectDir,
		BaselineVersion: baseSpec.Version,
		SIMIDs:          []string{entries[0].ID},
		Summary:         "Regressing edit",
		Changes: []FilePatch{
			{
				RelPath:       "tools.md",
				ExistedBefore: true,
				BeforeContent: origTools,
				AfterContent:  "Wiped unrelated instructions.\n",
			},
			{
				RelPath:       "models/gemini.md",
				ExistedBefore: false,
				AfterContent:  "Temp gemini hint.\n",
				Models:        []string{"gemini/eval-model"},
			},
		},
	}

	res, err := ApplyProposal(ledger, ps, badProp, ApplyOptions{
		GlobalDir:     globalDir,
		ProjectDir:    projectDir,
		HistoryPath:   histPath,
		RecordHistory: true,
	})
	if err != nil {
		t.Fatalf("ApplyProposal unexpected error: %v", err)
	}
	if res.Promoted || !res.RolledBack {
		t.Fatalf("expected auto-rollback on regression, got %+v", res)
	}
	if res.FinalVersion != baseSpec.Version {
		t.Fatalf("expected FinalVersion=%s after rollback, got %s", baseSpec.Version, res.FinalVersion)
	}
	if res.Proposal.Status != ProposalRolledBack {
		t.Fatalf("expected proposal status rolled_back, got %s", res.Proposal.Status)
	}

	// tools.md must be restored byte-for-byte including comment, and models/gemini.md removed + empty models/ pruned.
	gotTools, err := os.ReadFile(toolsPath)
	if err != nil || string(gotTools) != origTools {
		t.Fatalf("tools.md not cleanly restored: %q (err=%v)", string(gotTools), err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, "models")); !os.IsNotExist(err) {
		t.Fatalf("expected newly created models/ dir to be pruned on rollback")
	}
	// Failed gate must NOT verify SIM entry or append failed run to eval history.
	ent, err := ledger.Find(entries[0].ID)
	if err != nil || ent.Status != StatusOpen {
		t.Fatalf("expected SIM entry to stay open after rollback, got %+v", ent)
	}
	if _, err := os.Stat(histPath); !os.IsNotExist(err) {
		t.Fatalf("failed proposal must not record eval history")
	}
}

func TestManualRollbackSafetyAndBoundsValidation(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global")
	projectDir := filepath.Join(tmp, "project")
	ledger, entries := seedLoopTestLedger(t, tmp)
	ps, _ := OpenProposals(filepath.Join(tmp, "proposals.jsonl"))
	baseSpec := harness.Load(globalDir, projectDir)

	var lsEntryID string
	for _, e := range entries {
		if e.FailureClass == FailureToolError && e.Tool == "ls" {
			lsEntryID = e.ID
			break
		}
	}
	if lsEntryID == "" {
		t.Fatal("missing ls tool_error SIM entry")
	}

	prop, err := GenerateProposal(ledger, ProposeOptions{
		Scope:      "project",
		GlobalDir:  globalDir,
		ProjectDir: projectDir,
		SIMIDs:     []string{lsEntryID}, // ls tool_error -> tools.md
	})
	if err != nil || prop == nil {
		t.Fatal(err)
	}
	res, err := ApplyProposal(ledger, ps, prop, ApplyOptions{
		GlobalDir:  globalDir,
		ProjectDir: projectDir,
	})
	if err != nil || !res.Promoted {
		t.Fatalf("expected promote success, got res=%+v err=%v", res, err)
	}

	// Simulate manual edit on tools.md -> non-forced rollback refuses.
	toolsPath := filepath.Join(projectDir, "tools.md")
	cur, err := os.ReadFile(toolsPath)
	if err != nil {
		t.Fatalf("expected tools.md on disk after apply: %v", err)
	}
	if err := os.WriteFile(toolsPath, append(cur, []byte("\n# manual user note\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RollbackProposal(ledger, ps, prop.ID, RollbackOptions{GlobalDir: globalDir, ProjectDir: projectDir}); err == nil {
		t.Fatal("expected rollback without --force to fail after manual edit")
	}

	rb, err := RollbackProposal(ledger, ps, prop.ID, RollbackOptions{
		GlobalDir:  globalDir,
		ProjectDir: projectDir,
		Force:      true,
	})
	if err != nil {
		t.Fatalf("forced rollback failed: %v", err)
	}
	if rb.RestoredVersion != baseSpec.Version {
		t.Fatalf("expected RestoredVersion=%s, got %s", baseSpec.Version, rb.RestoredVersion)
	}
	if _, err := os.Stat(toolsPath); !os.IsNotExist(err) {
		t.Fatalf("expected newly created tools.md to be removed on rollback")
	}
	ent, _ := ledger.Find(lsEntryID)
	if ent.Status != StatusOpen {
		t.Fatalf("expected SIM entry reverted to open after rollback, got %s", ent.Status)
	}

	// Bounds & security validation checks.
	if err := ValidateHarnessRelPath("../outside.md"); err == nil {
		t.Fatal("expected traversal path error")
	}
	if err := ValidateHarnessRelPath("models/Gemini-1.5.md"); err == nil {
		t.Fatal("expected non-allowlisted model path error")
	}
	if err := ValidateProposalBounds(&Proposal{
		Changes: []FilePatch{{RelPath: "plan.md", AfterContent: "missing marker"}},
	}, ProposalBounds{}); err == nil {
		t.Fatal("expected plan.md invariant violation error")
	}
	if err := ValidateProposalBounds(&Proposal{
		Changes: []FilePatch{{RelPath: "tools.md", AfterContent: strings.Repeat("a", 5000)}},
	}, ProposalBounds{MaxAddedBytes: 128}); err == nil {
		t.Fatal("expected max-added-bytes violation error")
	}
}
