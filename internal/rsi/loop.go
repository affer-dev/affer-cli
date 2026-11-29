package rsi

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/harness"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
)

const (
	defaultMaxLoopIterations = 1
	hardMaxLoopIterations    = 5
)

// ApplyOptions configures applying, evaluating, and promoting/rolling back one Proposal.
type ApplyOptions struct {
	GlobalDir     string
	ProjectDir    string
	TargetDir     string
	IncludeSIM    bool
	SkipVerify    bool
	DryRun        bool
	HistoryPath   string
	RecordHistory bool
	Bounds        ProposalBounds
	ExtraCases    []EvalCase
}

// LoopStepResult summarizes one proposal apply+verify+promote/rollback step.
type LoopStepResult struct {
	Iteration       int         `json:"iteration"`
	Proposal        Proposal    `json:"proposal"`
	EvalReport      *EvalReport `json:"evalReport,omitempty"`
	Promoted        bool        `json:"promoted"`
	RolledBack      bool        `json:"rolledBack"`
	DryRun          bool        `json:"dryRun,omitempty"`
	BaselineVersion string      `json:"baselineVersion"`
	FinalVersion    string      `json:"finalVersion"`
	FailureReason   string      `json:"failureReason,omitempty"`
}

// RollbackOptions configures reverting a previously applied/verified Proposal.
type RollbackOptions struct {
	GlobalDir     string
	ProjectDir    string
	Force         bool
	KeepSIMStatus bool
}

// RollbackResult summarizes the files and harness state restored by a rollback.
type RollbackResult struct {
	Proposal        Proposal `json:"proposal"`
	RestoredFiles   []string `json:"restoredFiles,omitempty"`
	RemovedFiles    []string `json:"removedFiles,omitempty"`
	PreviousVersion string   `json:"previousVersion,omitempty"`
	RestoredVersion string   `json:"restoredVersion"`
}

// LoopOptions configures a bounded autonomous SIM -> harness -> eval -> promote loop.
type LoopOptions struct {
	Propose       ProposeOptions
	IncludeSIM    bool
	SkipVerify    bool
	DryRun        bool
	HistoryPath   string
	RecordHistory bool
	MaxIterations int
	Store         *store.Store
	Harvest       HarvestOptions
}

// LoopReport captures all steps executed in one RunLoop pass.
type LoopReport struct {
	HarvestReport *HarvestReport   `json:"harvestReport,omitempty"`
	Steps         []LoopStepResult `json:"steps"`
	PromotedCount int              `json:"promotedCount"`
	RollbackCount int              `json:"rollbackCount"`
	StopReason    string           `json:"stopReason"`
	FinalVersion  string           `json:"finalVersion"`
}

// ApplyProposal applies p to its target Tier-1 harness directory, evaluates it
// offline against baseline, and promotes or automatically rolls back.
func ApplyProposal(ledger *Ledger, propStore *ProposalStore, p *Proposal, opts ApplyOptions) (*LoopStepResult, error) {
	if p == nil {
		return nil, fmt.Errorf("rsi apply: proposal is required")
	}
	if err := ValidateProposalBounds(p, opts.Bounds); err != nil {
		return nil, err
	}
	targetDir := strings.TrimSpace(nonEmpty(p.TargetDir, opts.TargetDir))
	if targetDir == "" {
		return nil, fmt.Errorf("rsi apply: proposal target directory required")
	}
	globalDir, projectDir := resolveSpecDirs(p.Scope, targetDir, opts.GlobalDir, opts.ProjectDir)

	if err := verifyNoDiskDrift(targetDir, p.Changes); err != nil {
		return nil, err
	}

	baselineSpec := harness.Load(globalDir, projectDir)
	if opts.DryRun {
		return applyProposalDryRun(ledger, p, targetDir, globalDir, projectDir, baselineSpec, opts)
	}

	applied := cloneProposal(*p)
	applied.TargetDir = targetDir
	if applied.BaselineVersion == "" {
		applied.BaselineVersion = baselineSpec.Version
	}

	writtenCount, err := applyFilePatches(targetDir, applied.Changes)
	if err != nil {
		_, _, _ = restoreFilePatches(targetDir, applied.Changes[:writtenCount])
		return nil, fmt.Errorf("rsi apply: %w", err)
	}

	rollbackOnErr := func(reason string, rep *EvalReport, reasons []string) (*LoopStepResult, error) {
		if _, _, rErr := restoreFilePatches(targetDir, applied.Changes); rErr != nil {
			return nil, fmt.Errorf("rsi apply rollback failed (%s): %w", reason, rErr)
		}
		restoredSpec := harness.Load(globalDir, projectDir)
		applied.Status = ProposalRolledBack
		applied.RestoredVersion = restoredSpec.Version
		applied.UpdatedAt = time.Now().UnixMilli()
		applied.Note = reason
		if rep != nil {
			applied.EvalSummary = summarizeEvalReport(rep, reasons)
		}
		if propStore != nil {
			propStore.Put(applied)
			if sErr := propStore.Save(); sErr != nil {
				return nil, sErr
			}
		}
		return &LoopStepResult{
			Iteration:       1,
			Proposal:        applied,
			EvalReport:      rep,
			Promoted:        false,
			RolledBack:      true,
			BaselineVersion: baselineSpec.Version,
			FinalVersion:    restoredSpec.Version,
			FailureReason:   reason,
		}, nil
	}

	candidateSpec := harness.Load(globalDir, projectDir)
	applied.CandidateVersion = candidateSpec.Version

	if opts.SkipVerify {
		applied.Status = ProposalApplied
		applied.UpdatedAt = time.Now().UnixMilli()
		if propStore != nil {
			propStore.Put(applied)
			if err := propStore.Save(); err != nil {
				return rollbackOnErr(err.Error(), nil, nil)
			}
		}
		if ledger != nil {
			updateLedgerForProposal(ledger, applied.SIMIDs, StatusProposed, "")
			if err := ledger.Save(); err != nil {
				return nil, err
			}
		}
		return &LoopStepResult{
			Iteration:       1,
			Proposal:        applied,
			Promoted:        true,
			BaselineVersion: baselineSpec.Version,
			FinalVersion:    candidateSpec.Version,
		}, nil
	}

	cases, err := buildProposalEvalCases(ledger, &applied, globalDir, projectDir, opts)
	if err != nil {
		return rollbackOnErr("build eval suite: "+err.Error(), nil, []string{err.Error()})
	}

	rep, err := RunEvalSuite(EvalOptions{
		Spec:         candidateSpec,
		BaselineSpec: baselineSpec,
		Cases:        cases,
	})
	if err != nil {
		return rollbackOnErr("eval execution error: "+err.Error(), nil, []string{err.Error()})
	}

	ok, reason, failDetails := checkPromotionGate(&applied, baselineSpec, candidateSpec, rep)
	if !ok {
		return rollbackOnErr(reason, rep, failDetails)
	}

	if opts.RecordHistory && opts.HistoryPath != "" {
		_ = AppendEvalHistory(opts.HistoryPath, EvalHistoryRecord{
			Timestamp:      rep.Timestamp,
			HarnessVersion: rep.HarnessVersion,
			TotalCases:     rep.TotalCases,
			PassedCases:    rep.PassedCases,
			FailedCases:    rep.FailedCases,
			PassRate:       rep.PassRate,
			SignalCount:    rep.SignalCount,
			GatePassed:     rep.GatePassed,
		})
	}

	applied.Status = ProposalVerified
	applied.UpdatedAt = time.Now().UnixMilli()
	applied.EvalSummary = summarizeEvalReport(rep, nil)
	if propStore != nil {
		propStore.Put(applied)
		if err := propStore.Save(); err != nil {
			return nil, err
		}
	}
	if ledger != nil {
		updateLedgerForProposal(ledger, applied.SIMIDs, StatusVerified, candidateSpec.Version)
		if err := ledger.Save(); err != nil {
			return nil, err
		}
	}

	return &LoopStepResult{
		Iteration:       1,
		Proposal:        applied,
		EvalReport:      rep,
		Promoted:        true,
		BaselineVersion: baselineSpec.Version,
		FinalVersion:    candidateSpec.Version,
	}, nil
}

func applyProposalDryRun(ledger *Ledger, p *Proposal, targetDir, globalDir, projectDir string, baselineSpec *harness.Spec, opts ApplyOptions) (*LoopStepResult, error) {
	tmpRoot, err := os.MkdirTemp("", "affer-rsi-dryrun-*")
	if err != nil {
		return nil, fmt.Errorf("rsi dry-run: %w", err)
	}
	defer os.RemoveAll(tmpRoot)

	simGlobal := filepath.Join(tmpRoot, "global")
	simProject := filepath.Join(tmpRoot, "project")
	_ = copyDirIfExists(globalDir, simGlobal)
	_ = copyDirIfExists(projectDir, simProject)

	simTarget := simProject
	if strings.EqualFold(p.Scope, "global") || (targetDir != "" && targetDir == globalDir) {
		simTarget = simGlobal
	}
	if err := os.MkdirAll(simTarget, 0o755); err != nil {
		return nil, err
	}
	if _, err := applyFilePatches(simTarget, p.Changes); err != nil {
		return nil, fmt.Errorf("rsi dry-run patch: %w", err)
	}

	candSpec := harness.Load(simGlobal, simProject)
	simProp := cloneProposal(*p)
	simProp.BaselineVersion = baselineSpec.Version
	simProp.CandidateVersion = candSpec.Version

	if opts.SkipVerify {
		simProp.Status = ProposalApplied
		return &LoopStepResult{
			Iteration:       1,
			Proposal:        simProp,
			Promoted:        true,
			DryRun:          true,
			BaselineVersion: baselineSpec.Version,
			FinalVersion:    candSpec.Version,
		}, nil
	}

	cases, err := buildProposalEvalCases(ledger, &simProp, simGlobal, simProject, opts)
	if err != nil {
		return nil, err
	}
	rep, err := RunEvalSuite(EvalOptions{
		Spec:         candSpec,
		BaselineSpec: baselineSpec,
		Cases:        cases,
	})
	if err != nil {
		return nil, err
	}
	ok, reason, failDetails := checkPromotionGate(&simProp, baselineSpec, candSpec, rep)
	simProp.EvalSummary = summarizeEvalReport(rep, failDetails)
	if ok {
		simProp.Status = ProposalVerified
	} else {
		simProp.Status = ProposalRolledBack
		simProp.Note = reason
	}
	finalVer := baselineSpec.Version
	if ok {
		finalVer = candSpec.Version
	}
	return &LoopStepResult{
		Iteration:       1,
		Proposal:        simProp,
		EvalReport:      rep,
		Promoted:        ok,
		RolledBack:      !ok,
		DryRun:          true,
		BaselineVersion: baselineSpec.Version,
		FinalVersion:    finalVer,
		FailureReason:   reason,
	}, nil
}

// RollbackProposal reverts a previously applied/verified Proposal to its exact pre-apply snapshot.
func RollbackProposal(ledger *Ledger, propStore *ProposalStore, idOrPrefix string, opts RollbackOptions) (*RollbackResult, error) {
	if propStore == nil {
		return nil, fmt.Errorf("rsi rollback: proposal store is required")
	}
	var p *Proposal
	var err error
	if strings.TrimSpace(idOrPrefix) != "" {
		p, err = propStore.Find(idOrPrefix)
	} else {
		p, err = propStore.LatestByStatus(ProposalVerified, ProposalApplied)
	}
	if err != nil {
		return nil, fmt.Errorf("rsi rollback: %w", err)
	}
	if p.Status == ProposalRolledBack {
		return nil, fmt.Errorf("proposal %s was already rolled back", p.ID)
	}
	if p.Status != ProposalVerified && p.Status != ProposalApplied {
		return nil, fmt.Errorf("proposal %s has status %q and cannot be rolled back", p.ID, p.Status)
	}

	if !opts.Force {
		for _, ch := range p.Changes {
			full := filepath.Join(p.TargetDir, filepath.FromSlash(ch.RelPath))
			data, err := os.ReadFile(full)
			if err != nil {
				return nil, fmt.Errorf("harness file %s missing or modified since %s (pass --force to restore anyway): %w", ch.RelPath, p.ID, err)
			}
			if normalizeTextCRLF(string(data)) != normalizeTextCRLF(ch.AfterContent) {
				return nil, fmt.Errorf("harness file %s was edited after proposal %s (pass --force to overwrite)", ch.RelPath, p.ID)
			}
		}
	}

	globalDir, projectDir := resolveSpecDirs(p.Scope, p.TargetDir, opts.GlobalDir, opts.ProjectDir)
	prevSpec := harness.Load(globalDir, projectDir)

	restored, removed, err := restoreFilePatches(p.TargetDir, p.Changes)
	if err != nil {
		return nil, fmt.Errorf("rsi rollback restore: %w", err)
	}

	restoredSpec := harness.Load(globalDir, projectDir)
	p.Status = ProposalRolledBack
	p.RestoredVersion = restoredSpec.Version
	p.UpdatedAt = time.Now().UnixMilli()
	p.Note = "rolled back manually"
	propStore.Put(*p)
	if err := propStore.Save(); err != nil {
		return nil, err
	}

	if ledger != nil && !opts.KeepSIMStatus {
		stillCovered := activeCoveredSIMIDs(propStore, p.ID)
		changedLedger := false
		for _, sid := range p.SIMIDs {
			if stillCovered[sid] {
				continue
			}
			if _, err := ledger.SetStatus(sid, StatusOpen); err == nil {
				changedLedger = true
			}
		}
		if changedLedger {
			if err := ledger.Save(); err != nil {
				return nil, err
			}
		}
	}

	return &RollbackResult{
		Proposal:        *p,
		RestoredFiles:   restored,
		RemovedFiles:    removed,
		PreviousVersion: prevSpec.Version,
		RestoredVersion: restoredSpec.Version,
	}, nil
}

// RunLoop executes a bounded autonomous cycle: optional harvest -> propose -> apply -> eval gate -> promote/rollback.
func RunLoop(ledger *Ledger, propStore *ProposalStore, opts LoopOptions) (*LoopReport, error) {
	if ledger == nil {
		return nil, fmt.Errorf("rsi loop: ledger is required")
	}
	maxIters := opts.MaxIterations
	if maxIters <= 0 {
		maxIters = defaultMaxLoopIterations
	} else if maxIters > hardMaxLoopIterations {
		maxIters = hardMaxLoopIterations
	}
	if opts.DryRun {
		maxIters = 1
	}

	report := &LoopReport{}
	if opts.Store != nil {
		hRep, err := HarvestStore(opts.Store, ledger, opts.Harvest)
		if err != nil {
			return nil, fmt.Errorf("rsi loop harvest: %w", err)
		}
		report.HarvestReport = hRep
	}

	globalDir := opts.Propose.GlobalDir
	projectDir := opts.Propose.ProjectDir

	for iter := 1; iter <= maxIters; iter++ {
		prop, err := GenerateProposal(ledger, opts.Propose)
		if err != nil {
			return nil, err
		}
		if prop == nil {
			if iter == 1 {
				report.StopReason = "no_actionable_sim"
			} else {
				report.StopReason = "converged"
			}
			break
		}

		res, err := ApplyProposal(ledger, propStore, prop, ApplyOptions{
			GlobalDir:     globalDir,
			ProjectDir:    projectDir,
			TargetDir:     opts.Propose.TargetDir,
			IncludeSIM:    opts.IncludeSIM,
			SkipVerify:    opts.SkipVerify,
			DryRun:        opts.DryRun,
			HistoryPath:   opts.HistoryPath,
			RecordHistory: opts.RecordHistory,
			Bounds:        opts.Propose.Bounds,
		})
		if err != nil {
			return nil, err
		}
		res.Iteration = iter
		report.Steps = append(report.Steps, *res)
		if res.Promoted {
			report.PromotedCount++
		}
		if res.RolledBack {
			report.RollbackCount++
			report.StopReason = "gate_failed_rolled_back"
			break
		}
		if opts.DryRun {
			report.StopReason = "dry_run_complete"
			break
		}
		if opts.SkipVerify {
			// SkipVerify sets SIM entries to proposed; unless IncludeProposed is explicitly true, next pass checks remaining open entries.
			continue
		}
	}

	if report.StopReason == "" {
		report.StopReason = "max_iterations_reached"
	}
	finalSpec := harness.Load(globalDir, projectDir)
	report.FinalVersion = finalSpec.Version
	return report, nil
}

func resolveSpecDirs(scope, targetDir, globalDir, projectDir string) (string, string) {
	if strings.EqualFold(scope, "global") {
		if globalDir == "" {
			globalDir = targetDir
		}
	} else if projectDir == "" {
		projectDir = targetDir
	}
	return globalDir, projectDir
}

func verifyNoDiskDrift(targetDir string, changes []FilePatch) error {
	for _, ch := range changes {
		if err := ValidateHarnessRelPath(ch.RelPath); err != nil {
			return err
		}
		full := filepath.Join(targetDir, filepath.FromSlash(ch.RelPath))
		data, err := os.ReadFile(full)
		exists := err == nil
		if exists != ch.ExistedBefore {
			return fmt.Errorf("target harness file %s existence changed since proposal was created; regenerate proposal", ch.RelPath)
		}
		if exists && normalizeTextCRLF(string(data)) != normalizeTextCRLF(ch.BeforeContent) {
			return fmt.Errorf("target harness file %s changed since proposal was created; regenerate proposal", ch.RelPath)
		}
	}
	return nil
}

func applyFilePatches(targetDir string, changes []FilePatch) (int, error) {
	for i, ch := range changes {
		if err := ValidateHarnessRelPath(ch.RelPath); err != nil {
			return i, err
		}
		full := filepath.Join(targetDir, filepath.FromSlash(ch.RelPath))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return i, err
		}
		if err := os.WriteFile(full, []byte(ch.AfterContent), 0o644); err != nil {
			return i, err
		}
	}
	return len(changes), nil
}

func restoreFilePatches(targetDir string, changes []FilePatch) (restored, removed []string, err error) {
	for _, ch := range changes {
		if err := ValidateHarnessRelPath(ch.RelPath); err != nil {
			return restored, removed, err
		}
		full := filepath.Join(targetDir, filepath.FromSlash(ch.RelPath))
		if ch.ExistedBefore {
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return restored, removed, err
			}
			if err := os.WriteFile(full, []byte(ch.BeforeContent), 0o644); err != nil {
				return restored, removed, err
			}
			restored = append(restored, full)
		} else {
			if rmErr := os.Remove(full); rmErr == nil {
				removed = append(removed, full)
				pruneEmptyHarnessDirs(targetDir, filepath.Dir(full))
			} else if !os.IsNotExist(rmErr) {
				return restored, removed, rmErr
			}
		}
	}
	return restored, removed, nil
}

func pruneEmptyHarnessDirs(rootDir, curDir string) {
	cleanRoot := filepath.Clean(rootDir)
	for {
		cleanCur := filepath.Clean(curDir)
		if cleanCur == "." || cleanCur == cleanRoot || len(cleanCur) <= len(cleanRoot) {
			break
		}
		entries, err := os.ReadDir(cleanCur)
		if err != nil || len(entries) > 0 {
			break
		}
		if err := os.Remove(cleanCur); err != nil {
			break
		}
		curDir = filepath.Dir(cleanCur)
	}
}

func evalDirForHarness(harnessDir string) string {
	if strings.TrimSpace(harnessDir) == "" {
		return ""
	}
	return filepath.Join(harnessDir, "evals")
}

func buildProposalEvalCases(ledger *Ledger, p *Proposal, globalDir, projectDir string, opts ApplyOptions) ([]EvalCase, error) {
	cases, err := LoadEvalCases(evalDirForHarness(globalDir), evalDirForHarness(projectDir))
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(cases))
	for _, ec := range cases {
		seen[ec.ID] = true
	}
	appendUnique := func(extra []EvalCase) {
		for _, ec := range extra {
			if !seen[ec.ID] {
				seen[ec.ID] = true
				cases = append(cases, ec)
			}
		}
	}
	if opts.IncludeSIM && ledger != nil {
		appendUnique(GenerateCasesFromLedger(ledger, 0))
	}
	appendUnique(opts.ExtraCases)
	appendUnique(generateVerificationCasesForProposal(p))
	return cases, nil
}

func generateVerificationCasesForProposal(p *Proposal) []EvalCase {
	if p == nil {
		return nil
	}
	var out []EvalCase
	for _, ch := range p.Changes {
		if len(ch.ExpectedTerms) == 0 {
			continue
		}
		model := "openrouter/eval-model"
		if len(ch.Models) > 0 && strings.Contains(ch.Models[0], "/") {
			model = ch.Models[0]
		}
		permMode := "bypassPermissions"
		if ch.PlanModeOnly || filepath.ToSlash(ch.RelPath) == "plan.md" {
			permMode = "plan"
		}
		safeID := strings.NewReplacer("/", "_", ".", "_").Replace(ch.RelPath)
		out = append(out, EvalCase{
			ID:             fmt.Sprintf("verify_%s_%s", p.ID, safeID),
			Name:           "Verify proposal guardrail active: " + ch.RelPath,
			Description:    "Confirms proposed Tier-1 rule enters composed prompt cleanly with zero friction signals.",
			Category:       "proposal_verify",
			Source:         "proposal",
			Model:          model,
			PermissionMode: permMode,
			Prompt:         "Acknowledge active workspace instructions.",
			Rounds: []EvalScriptRound{
				{Text: "Guardrail active.", StopReason: schema.StopEndTurn},
			},
			Expect: EvalExpect{
				CompleteReason:    schema.CompleteDone,
				PromptContains:    slices.Clone(ch.ExpectedTerms),
				StrictZeroSignals: true,
				RecordTurnVersion: true,
			},
		})
	}
	return out
}

func checkPromotionGate(p *Proposal, baselineSpec, candSpec *harness.Spec, rep *EvalReport) (ok bool, reason string, details []string) {
	if rep == nil {
		return false, "eval report missing", []string{"eval report missing"}
	}
	if candSpec.Version == baselineSpec.Version {
		return false, "proposal produced no effective harness_version change", []string{"effective harness version unchanged (" + candSpec.Version + ")"}
	}
	if !rep.GatePassed {
		for _, r := range rep.Results {
			if !r.Passed {
				details = append(details, r.ID+": "+strings.Join(r.Failures, "; "))
			}
		}
		return false, fmt.Sprintf("eval gate failed (%d/%d passed)", rep.PassedCases, rep.TotalCases), details
	}
	if len(rep.RegressedCases) > 0 {
		details = append(details, "regressed: "+strings.Join(rep.RegressedCases, ", "))
		return false, fmt.Sprintf("eval detected regressions (%s)", strings.Join(rep.RegressedCases, ", ")), details
	}
	if rep.HasBaseline && rep.DeltaPassRate < 0 {
		details = append(details, fmt.Sprintf("pass rate dropped from %.1f%% to %.1f%%", rep.BaselinePassRate*100, rep.PassRate*100))
		return false, "eval pass rate regressed vs baseline", details
	}
	return true, "", nil
}

func summarizeEvalReport(rep *EvalReport, failureReasons []string) *EvalSummary {
	if rep == nil {
		return nil
	}
	return &EvalSummary{
		Timestamp:        rep.Timestamp,
		TotalCases:       rep.TotalCases,
		PassedCases:      rep.PassedCases,
		FailedCases:      rep.FailedCases,
		PassRate:         rep.PassRate,
		BaselinePassRate: rep.BaselinePassRate,
		DeltaPassRate:    rep.DeltaPassRate,
		SignalCount:      rep.SignalCount,
		GatePassed:       rep.GatePassed,
		ImprovedCases:    slices.Clone(rep.ImprovedCases),
		RegressedCases:   slices.Clone(rep.RegressedCases),
		FailureReasons:   slices.Clone(failureReasons),
	}
}

func updateLedgerForProposal(ledger *Ledger, simIDs []string, status, harnessVersion string) {
	for _, sid := range simIDs {
		_, _ = ledger.SetStatusWithVersion(sid, status, harnessVersion)
	}
}

func activeCoveredSIMIDs(ps *ProposalStore, excludeProposalID string) map[string]bool {
	covered := make(map[string]bool)
	for _, p := range ps.List(0, "") {
		if p.ID == excludeProposalID {
			continue
		}
		if p.Status == ProposalVerified || p.Status == ProposalApplied {
			for _, sid := range p.SIMIDs {
				covered[sid] = true
			}
		}
	}
	return covered
}

func copyDirIfExists(src, dst string) error {
	if strings.TrimSpace(src) == "" {
		return nil
	}
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
}

func normalizeTextCRLF(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}
