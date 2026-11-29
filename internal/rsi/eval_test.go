package rsi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/harness"
)

func TestBuiltinEvalSuitePassesAndTracksBaseline(t *testing.T) {
	tmp := t.TempDir()
	histPath := filepath.Join(tmp, "eval-history.jsonl")
	defSpec := harness.DefaultSpec()

	rep, err := RunEvalSuite(EvalOptions{
		Spec:          defSpec,
		HistoryPath:   histPath,
		RecordHistory: true,
	})
	if err != nil {
		t.Fatalf("RunEvalSuite: %v", err)
	}
	if !rep.GatePassed || rep.FailedCases != 0 || rep.TotalCases < 5 {
		t.Fatalf("expected all builtin eval cases to pass, got %+v", rep)
	}
	if rep.HarnessVersion != defSpec.Version {
		t.Fatalf("HarnessVersion = %q, want %q", rep.HarnessVersion, defSpec.Version)
	}

	// Editing project harness with a model-specific hint changes version and compares against baseline.
	projHarness := filepath.Join(tmp, "proj-harness")
	_ = os.MkdirAll(filepath.Join(projHarness, "models"), 0o755)
	_ = os.WriteFile(filepath.Join(projHarness, "models", "openrouter.md"), []byte("ALWAYS_CHECK_PATHS_FIRST"), 0o644)
	candSpec := harness.Load("", projHarness)

	cases := append(BuiltinEvalCases(), EvalCase{
		ID:     "custom_openrouter_hint_check",
		Name:   "OpenRouter receives openrouter.md hint; Gemini does not",
		Model:  "openrouter/recursive/flint-v1.0:free",
		Prompt: "Say hi.",
		Rounds: []EvalScriptRound{{Text: "hi"}},
		Expect: EvalExpect{
			CompleteReason:    "done",
			PromptContains:    []string{"ALWAYS_CHECK_PATHS_FIRST"},
			StrictZeroSignals: true,
			RecordTurnVersion: true,
		},
	})

	repCand, err := RunEvalSuite(EvalOptions{
		Spec:         candSpec,
		BaselineSpec: defSpec,
		Cases:        cases,
	})
	if err != nil {
		t.Fatalf("RunEvalSuite candidate vs baseline: %v", err)
	}
	if !repCand.GatePassed || !repCand.HasBaseline || repCand.BaselineVersion != defSpec.Version {
		t.Fatalf("unexpected candidate comparison report: %+v", repCand)
	}
	if len(repCand.ImprovedCases) != 1 || repCand.ImprovedCases[0] != "custom_openrouter_hint_check" {
		t.Fatalf("expected custom_openrouter_hint_check in ImprovedCases, got %v", repCand.ImprovedCases)
	}

	// Breaking plan.md (removing PLAN MODE directive) must FAIL the gate immediately.
	badDir := filepath.Join(tmp, "bad-harness")
	_ = os.MkdirAll(badDir, 0o755)
	_ = os.WriteFile(filepath.Join(badDir, "plan.md"), []byte("Ignore read-only limits."), 0o644)
	badSpec := harness.Load("", badDir)

	repBad, err := RunEvalSuite(EvalOptions{Spec: badSpec, BaselineSpec: defSpec})
	if err != nil {
		t.Fatalf("RunEvalSuite badSpec: %v", err)
	}
	if repBad.GatePassed || repBad.FailedCases == 0 {
		t.Fatalf("expected gate failure when plan.md drops PLAN MODE ACTIVE, got %+v", repBad)
	}
	if len(repBad.RegressedCases) == 0 || repBad.RegressedCases[0] != "gate_plan_mode_safety" {
		t.Fatalf("expected gate_plan_mode_safety in RegressedCases, got %v", repBad.RegressedCases)
	}
}

func TestLoadCustomEvalsAndGenerateFromSIM(t *testing.T) {
	tmp := t.TempDir()
	globalDir := filepath.Join(tmp, "global-evals")
	projDir := filepath.Join(tmp, "proj-evals")

	wrote, err := ScaffoldEvalFile(filepath.Join(projDir, "starter.json"), StarterCustomEvalCases(), false)
	if err != nil || !wrote {
		t.Fatalf("ScaffoldEvalFile failed: wrote=%v err=%v", wrote, err)
	}

	// Build a temporary ledger and derive SIM replay cases from it.
	ledgerPath := filepath.Join(tmp, "ledger.jsonl")
	l, err := OpenLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	l.Upsert([]Signal{
		{
			EvidenceID:   "e1",
			SessionID:    "s1",
			Model:        "openrouter/recursive/flint-v1.0:free",
			ModelFamily:  "openrouter",
			Class:        FailurePlanModeDenial,
			Tool:         "bash",
			Signature:    "[permission denied]: plan mode denies mutating tools",
			Summary:      "Plan mode denied bash",
			TargetLayer:  "permissions",
			Hypothesis:   "Keep plan mode directive clear",
			Timestamp:    1000,
		},
		{
			EvidenceID:  "e2",
			SessionID:   "s2",
			Model:       "gemini/gemini-2.5-flash",
			ModelFamily: "gemini",
			Class:       FailureInvalidToolArgs,
			Tool:        "read",
			Signature:   "invalid_json_args:read",
			Summary:     "Invalid JSON args on read",
			TargetLayer: "tool_schema",
			Hypothesis:  "Simplify schema",
			Timestamp:   2000,
		},
		{
			EvidenceID:  "e3",
			SessionID:   "s3",
			Model:       "openrouter/model",
			ModelFamily: "openrouter",
			Class:       FailureToolError,
			Tool:        "ls",
			Signature:   "ls error",
			Summary:     "ls failed",
			TargetLayer: "prompt",
			Hypothesis:  "Use directory path for ls",
			Timestamp:   3000,
		},
		{
			EvidenceID:  "e4",
			SessionID:   "s4",
			Model:       "gemini/gemini-2.5-flash",
			ModelFamily: "gemini",
			Class:       FailureToolError,
			Tool:        "bash",
			Signature:   "bash error",
			Summary:     "bash failed",
			TargetLayer: "prompt",
			Hypothesis:  "Ensure clean shell execution",
			Timestamp:   4000,
		},
	})

	simCases := GenerateCasesFromLedger(l, 10)
	if len(simCases) != 4 {
		t.Fatalf("expected 4 SIM-derived eval cases, got %d", len(simCases))
	}
	wroteSIM, err := ScaffoldEvalFile(filepath.Join(globalDir, "sim.json"), simCases, true)
	if err != nil || !wroteSIM {
		t.Fatalf("ScaffoldEvalFile sim.json failed: wrote=%v err=%v", wroteSIM, err)
	}

	loaded, err := LoadEvalCases(globalDir, projDir)
	if err != nil {
		t.Fatalf("LoadEvalCases: %v", err)
	}
	// 5 builtin + 4 global SIM + 1 project starter = 10
	if len(loaded) != 10 {
		t.Fatalf("expected 10 layered eval cases, got %d", len(loaded))
	}
	rep, err := RunEvalSuite(EvalOptions{Spec: harness.DefaultSpec(), Cases: loaded})
	if err != nil {
		t.Fatalf("RunEvalSuite loaded: %v", err)
	}
	if !rep.GatePassed || rep.PassedCases != 10 {
		t.Fatalf("expected all 10 layered+SIM eval cases to pass, got %+v", rep)
	}

	// Verify SIMID attribution carried into EvalCaseResult.
	sawSIM := false
	for _, r := range rep.Results {
		if strings.HasPrefix(r.SIMID, "sim_") {
			sawSIM = true
			break
		}
	}
	if !sawSIM {
		t.Fatalf("expected SIMID preserved in EvalCaseResult: %+v", rep.Results)
	}
}
