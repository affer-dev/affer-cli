package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/harness"
	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/rsi"
	"github.com/affer-dev/affer/internal/store"
)

// cmdRSI implements `affer rsi` subcommands for SIM harvesting, Tier-1 harness specs,
// offline eval gates, and bounded propose/apply/verify/rollback loops.
func (c *CLI) cmdRSI(args []string) int {
	var sub, classFilter, modelFilter, statusFilter, ledgerPath, categoryFilter, caseFilter string
	var simIDs []string
	var allProjects, includeArchived, asJSON, globalOnly, forceOverwrite, compareDefault, fromSIM, noRecord, noFail bool
	var dryRun, noVerify, includeProposed, keepSIM, harvestFirst bool
	limit := 0
	maxFiles := 0
	maxAddedBytes := 0
	iterations := 0
	var positional []string

	for i := 0; i < len(args); i++ {
		a := args[i]
		key, after, hasEq := strings.Cut(a, "=")
		nextVal := func(flag string) (string, bool) {
			if hasEq {
				return after, true
			}
			if i+1 >= len(args) {
				fmt.Fprintf(c.err(), "affer rsi: %s requires a value\n", flag)
				return "", false
			}
			i++
			return args[i], true
		}
		parsePosInt := func(flag string) (int, bool) {
			v, ok := nextVal(flag)
			if !ok {
				return 0, false
			}
			var n int
			if _, err := fmt.Sscanf(v, "%d", &n); err != nil || n <= 0 {
				fmt.Fprintf(c.err(), "affer rsi: invalid %s %q\n", flag, v)
				return 0, false
			}
			return n, true
		}
		switch {
		case a == "--all":
			allProjects = true
		case a == "--archived":
			includeArchived = true
		case a == "--json":
			asJSON = true
		case a == "--global":
			globalOnly = true
		case a == "--force":
			forceOverwrite = true
		case a == "--compare-default":
			compareDefault = true
		case a == "--from-sim":
			fromSIM = true
		case a == "--no-record":
			noRecord = true
		case a == "--no-fail":
			noFail = true
		case a == "--dry-run":
			dryRun = true
		case a == "--no-verify":
			noVerify = true
		case a == "--include-proposed":
			includeProposed = true
		case a == "--keep-sim":
			keepSIM = true
		case a == "--harvest":
			harvestFirst = true
		case key == "--sim":
			v, ok := nextVal("--sim")
			if !ok {
				return ExitUsage
			}
			for _, part := range strings.Split(v, ",") {
				if p := strings.TrimSpace(part); p != "" {
					simIDs = append(simIDs, p)
				}
			}
		case key == "--category":
			v, ok := nextVal("--category")
			if !ok {
				return ExitUsage
			}
			categoryFilter = strings.TrimSpace(v)
		case key == "--case":
			v, ok := nextVal("--case")
			if !ok {
				return ExitUsage
			}
			caseFilter = strings.TrimSpace(v)
		case key == "--limit":
			n, ok := parsePosInt("--limit")
			if !ok {
				return ExitUsage
			}
			limit = n
		case key == "--max-files":
			n, ok := parsePosInt("--max-files")
			if !ok {
				return ExitUsage
			}
			maxFiles = n
		case key == "--max-added-bytes":
			n, ok := parsePosInt("--max-added-bytes")
			if !ok {
				return ExitUsage
			}
			maxAddedBytes = n
		case key == "--iterations":
			n, ok := parsePosInt("--iterations")
			if !ok {
				return ExitUsage
			}
			iterations = n
		case key == "--class":
			v, ok := nextVal("--class")
			if !ok {
				return ExitUsage
			}
			classFilter = strings.TrimSpace(v)
		case key == "--model":
			v, ok := nextVal("--model")
			if !ok {
				return ExitUsage
			}
			modelFilter = strings.TrimSpace(v)
		case key == "--status":
			v, ok := nextVal("--status")
			if !ok {
				return ExitUsage
			}
			statusFilter = strings.TrimSpace(v)
		case key == "--ledger":
			v, ok := nextVal("--ledger")
			if !ok {
				return ExitUsage
			}
			ledgerPath = strings.TrimSpace(v)
		default:
			if strings.HasPrefix(a, "-") && len(a) > 1 {
				fmt.Fprintf(c.err(), "affer rsi: unknown flag %q\n", a)
				return ExitUsage
			}
			if sub == "" {
				sub = a
			} else {
				positional = append(positional, a)
			}
		}
	}
	if sub == "" {
		sub = "status"
	}

	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return ExitError
	}
	if sub == "harness" {
		return c.cmdRSIHarness(cfg, positional, modelFilter, globalOnly, forceOverwrite, asJSON)
	}
	if ledgerPath == "" {
		ledgerPath = paths.SimLedgerPath(c.effectiveDataDir(cfg))
	}
	if sub == "eval" {
		return c.cmdRSIEval(cfg, positional, ledgerPath, categoryFilter, caseFilter, limit, globalOnly, forceOverwrite, compareDefault, fromSIM, noRecord, noFail, asJSON)
	}
	ledger, err := rsi.OpenLedger(ledgerPath)
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi: %v\n", err)
		return ExitError
	}

	switch sub {
	case "harvest":
		st, err := store.Open(dbPath(cfg))
		if err != nil {
			fmt.Fprintf(c.err(), "affer: cannot open database: %v\n", err)
			return ExitError
		}
		defer st.Close()

		rep, err := rsi.HarvestStore(st, ledger, rsi.HarvestOptions{
			ProjectDir:      projectDir(),
			AllProjects:     allProjects,
			IncludeArchived: includeArchived,
			Limit:           limit,
		})
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi harvest: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
			return ExitOK
		}
		fmt.Fprintf(c.out(), "scanned=%d with_signals=%d signals=%d created=%d updated=%d total_sim=%d\nledger=%s\n",
			rep.SessionsScanned, rep.SessionsWithSignals, rep.SignalsFound,
			rep.EntriesCreated, rep.EntriesUpdated, rep.TotalLedgerEntries, rep.LedgerPath)
		if len(rep.ClassCounts) > 0 {
			classes := make([]string, 0, len(rep.ClassCounts))
			for k := range rep.ClassCounts {
				classes = append(classes, string(k))
			}
			sort.Strings(classes)
			var parts []string
			for _, cls := range classes {
				parts = append(parts, fmt.Sprintf("%s=%d", cls, rep.ClassCounts[rsi.FailureClass(cls)]))
			}
			fmt.Fprintf(c.out(), "signals_by_class: %s\n", strings.Join(parts, "  "))
		}
		for _, e := range rep.TopEntries {
			fmt.Fprintf(c.out(), "  %s [%s] %-18s model=%-10s count=%-3d %s\n",
				e.ID, e.Status, e.FailureClass, nonEmptyCLI(e.ModelFamily, "unknown"), e.Occurrences, truncateCLI(e.Signature, 70))
		}
		return ExitOK

	case "status", "list":
		if limit <= 0 {
			limit = 20
		}
		entries := ledger.Entries(rsi.FilterOptions{
			Class:       rsi.FailureClass(classFilter),
			ModelFamily: modelFilter,
			Status:      statusFilter,
			Limit:       limit,
		})
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{
				"ledgerPath":   ledgerPath,
				"totalEntries": ledger.Count(),
				"entries":      entries,
			})
			return ExitOK
		}
		if len(entries) == 0 {
			fmt.Fprintf(c.out(), "no SIM entries in %s (run `affer rsi harvest` to analyze sessions)\n", ledgerPath)
			return ExitOK
		}
		fmt.Fprintf(c.out(), "SIM ledger: %s (%d entries total)\n", ledgerPath, ledger.Count())
		for _, e := range entries {
			toolInfo := ""
			if e.Tool != "" {
				toolInfo = " tool=" + e.Tool
			}
			fmt.Fprintf(c.out(), "%s  [%s]  count=%-3d  class=%-18s  model=%-10s%s\n  sig: %s\n  fix (%s): %s\n",
				e.ID, e.Status, e.Occurrences, e.FailureClass, nonEmptyCLI(e.ModelFamily, "unknown"), toolInfo,
				truncateCLI(e.Signature, 90), e.TargetLayer, e.Hypothesis)
		}
		return ExitOK

	case "show":
		if len(positional) == 0 {
			fmt.Fprintln(c.err(), "usage: affer rsi show <id|prefix> [--json]")
			return ExitUsage
		}
		entry, err := ledger.Find(positional[0])
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi show: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(entry)
			return ExitOK
		}
		fmt.Fprintf(c.out(), "ID:          %s\nStatus:      %s\nClass:       %s\nModel:       %s (seen: %s)\nTool:        %s\nLayer:       %s\nOccurrences: %d\nFirst Seen:  %s\nLast Seen:   %s\nSignature:   %s\nSummary:     %s\nHypothesis:  %s\n",
			entry.ID, entry.Status, entry.FailureClass, nonEmptyCLI(entry.ModelFamily, "unknown"),
			strings.Join(entry.ModelsSeen, ", "), nonEmptyCLI(entry.Tool, "-"), entry.TargetLayer,
			entry.Occurrences, formatUnixMs(entry.FirstSeenAt), formatUnixMs(entry.LastSeenAt),
			entry.Signature, entry.ProblemSummary, entry.Hypothesis)
		if entry.SampleTrace != "" {
			fmt.Fprintf(c.out(), "Trace:       %s\n", entry.SampleTrace)
		}
		if len(entry.SessionIDs) > 0 {
			fmt.Fprintf(c.out(), "Sessions:    %s\n", strings.Join(entry.SessionIDs, ", "))
		}
		if len(entry.HarnessVersionsSeen) > 0 {
			fmt.Fprintf(c.out(), "Harness:     %s\n", strings.Join(entry.HarnessVersionsSeen, ", "))
		}
		return ExitOK

	case "mark":
		if len(positional) < 2 {
			fmt.Fprintln(c.err(), "usage: affer rsi mark <id|prefix> <open|proposed|verified|pruned> [--json]")
			return ExitUsage
		}
		updated, err := ledger.SetStatus(positional[0], positional[1])
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi mark: %v\n", err)
			return ExitUsage
		}
		if err := ledger.Save(); err != nil {
			fmt.Fprintf(c.err(), "affer rsi mark: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(updated)
			return ExitOK
		}
		fmt.Fprintf(c.out(), "%s status=%s\n", updated.ID, updated.Status)
		return ExitOK

	case "propose":
		return c.cmdRSIPropose(cfg, ledger, simIDs, classFilter, modelFilter, limit, maxFiles, maxAddedBytes, globalOnly, includeProposed, dryRun, asJSON)

	case "proposals":
		return c.cmdRSIProposals(cfg, positional, statusFilter, limit, asJSON)

	case "apply":
		return c.cmdRSIApply(cfg, ledger, positional, simIDs, maxFiles, maxAddedBytes, globalOnly, fromSIM, noVerify, noRecord, noFail, dryRun, asJSON)

	case "rollback":
		return c.cmdRSIRollback(cfg, ledger, positional, forceOverwrite, keepSIM, asJSON)

	case "loop":
		return c.cmdRSILoop(cfg, ledger, simIDs, classFilter, modelFilter, limit, maxFiles, maxAddedBytes, iterations, globalOnly, includeProposed, harvestFirst, allProjects, includeArchived, fromSIM, noVerify, noRecord, noFail, dryRun, asJSON)

	default:
		fmt.Fprintf(c.err(), "affer rsi: unknown subcommand %q (want harvest|status|show|mark|harness|eval|propose|proposals|apply|rollback|loop)\n", sub)
		return ExitUsage
	}
}

func (c *CLI) cmdRSIEval(cfg *config.Config, positional []string, ledgerPath, category, caseID string, limit int, globalOnly, force, compareDefault, fromSIM, noRecord, noFail, asJSON bool) int {
	action := "run"
	if len(positional) > 0 {
		action = positional[0]
	}
	root := projectDir()

	loadAllCases := func(includeSIM bool) ([]rsi.EvalCase, error) {
		cases, err := rsi.LoadEvalCases(paths.GlobalEvalDir(), paths.ProjectEvalDir(root))
		if err != nil {
			return nil, err
		}
		if includeSIM {
			ledger, err := rsi.OpenLedger(ledgerPath)
			if err != nil {
				return nil, err
			}
			simCases := rsi.GenerateCasesFromLedger(ledger, limit)
			seen := make(map[string]bool, len(cases))
			for _, ec := range cases {
				seen[ec.ID] = true
			}
			for _, sc := range simCases {
				if !seen[sc.ID] {
					seen[sc.ID] = true
					cases = append(cases, sc)
				}
			}
		}
		return cases, nil
	}

	switch action {
	case "init":
		targetDir := paths.ProjectEvalDir(root)
		scope := "project"
		if globalOnly {
			targetDir = paths.GlobalEvalDir()
			scope = "global"
		}
		dst := filepath.Join(targetDir, "starter.json")
		wrote, err := rsi.ScaffoldEvalFile(dst, rsi.StarterCustomEvalCases(), force)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi eval init: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{"scope": scope, "path": dst, "written": wrote})
			return ExitOK
		}
		if wrote {
			fmt.Fprintf(c.out(), "Scope: %s\nWrote: %s\n", scope, dst)
		} else {
			fmt.Fprintf(c.out(), "Scope: %s\nExists: %s (pass --force to overwrite)\n", scope, dst)
		}
		return ExitOK

	case "from-sim":
		ledger, err := rsi.OpenLedger(ledgerPath)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi eval from-sim: %v\n", err)
			return ExitError
		}
		cases := rsi.GenerateCasesFromLedger(ledger, limit)
		if len(cases) == 0 {
			if asJSON {
				fmt.Fprintln(c.out(), `{"cases": 0, "written": false}`)
				return ExitOK
			}
			fmt.Fprintf(c.out(), "no replayable SIM entries in %s\n", ledgerPath)
			return ExitOK
		}
		targetDir := paths.ProjectEvalDir(root)
		scope := "project"
		if globalOnly {
			targetDir = paths.GlobalEvalDir()
			scope = "global"
		}
		dst := filepath.Join(targetDir, "sim-regressions.json")
		wrote, err := rsi.ScaffoldEvalFile(dst, cases, force)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi eval from-sim: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{"scope": scope, "path": dst, "cases": len(cases), "written": wrote})
			return ExitOK
		}
		if wrote {
			fmt.Fprintf(c.out(), "Scope: %s\nWrote: %s (%d SIM replay cases)\n", scope, dst, len(cases))
		} else {
			fmt.Fprintf(c.out(), "Scope: %s\nExists: %s (%d candidates; pass --force to update)\n", scope, dst, len(cases))
		}
		return ExitOK

	case "list":
		cases, err := loadAllCases(fromSIM)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi eval list: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{"cases": cases})
			return ExitOK
		}
		for _, ec := range cases {
			fmt.Fprintf(c.out(), "%-32s [%-7s] cat=%-14s model=%-28s %s\n",
				ec.ID, nonEmptyCLI(ec.Source, "builtin"), nonEmptyCLI(ec.Category, "-"), nonEmptyCLI(ec.Model, "-"), ec.Name)
		}
		return ExitOK

	case "run":
		cases, err := loadAllCases(fromSIM)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi eval: %v\n", err)
			return ExitError
		}
		spec := harness.LoadForProject(root)
		var baselineSpec *harness.Spec
		if compareDefault {
			baselineSpec = harness.DefaultSpec()
		}
		recordHist := !noRecord && category == "" && caseID == ""
		histPath := paths.SimEvalHistoryPath(c.effectiveDataDir(cfg))

		rep, err := rsi.RunEvalSuite(rsi.EvalOptions{
			Spec:          spec,
			BaselineSpec:  baselineSpec,
			Cases:         cases,
			Category:      category,
			CaseID:        caseID,
			HistoryPath:   histPath,
			RecordHistory: recordHist,
		})
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi eval: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
			if !rep.GatePassed && !noFail {
				return ExitError
			}
			return ExitOK
		}
		gateStatus := "PASS"
		if !rep.GatePassed {
			gateStatus = "FAIL"
		}
		fmt.Fprintf(c.out(), "Gate:     %s (%d/%d passed · %.1f%%)  signals=%d  duration=%dms\nVersion:  %s\n",
			gateStatus, rep.PassedCases, rep.TotalCases, rep.PassRate*100, rep.SignalCount, rep.DurationMs, rep.HarnessVersion)
		if rep.HasBaseline {
			fmt.Fprintf(c.out(), "Baseline: %s (%.1f%% · delta %+.1f%%)\n",
				rep.BaselineVersion, rep.BaselinePassRate*100, rep.DeltaPassRate*100)
			if len(rep.ImprovedCases) > 0 {
				fmt.Fprintf(c.out(), "Improved: %s\n", strings.Join(rep.ImprovedCases, ", "))
			}
			if len(rep.RegressedCases) > 0 {
				fmt.Fprintf(c.out(), "Regressed:%s\n", " "+strings.Join(rep.RegressedCases, ", "))
			}
		}
		for _, r := range rep.Results {
			tag := "PASS"
			if !r.Passed {
				tag = "FAIL"
			}
			fmt.Fprintf(c.out(), "  [%s] %-32s (%dms) [%-10s] %s\n",
				tag, r.ID, r.DurationMs, nonEmptyCLI(r.Category, "-"), r.Name)
			for _, f := range r.Failures {
				fmt.Fprintf(c.out(), "         -> %s\n", f)
			}
		}
		if !rep.GatePassed && !noFail {
			return ExitError
		}
		return ExitOK

	default:
		fmt.Fprintf(c.err(), "usage: affer rsi eval <run|list|init|from-sim> [--category <c>] [--case <id>] [--compare-default] [--from-sim] [--no-record] [--no-fail] [--global] [--force] [--json]\n")
		return ExitUsage
	}
}

func (c *CLI) cmdRSIHarness(cfg *config.Config, positional []string, modelRef string, globalOnly, force, asJSON bool) int {
	action := "show"
	if len(positional) > 0 {
		action = positional[0]
	}
	root := projectDir()

	switch action {
	case "init":
		targetDir := paths.ProjectHarnessDir(root)
		scope := "project"
		if globalOnly {
			targetDir = paths.GlobalHarnessDir()
			scope = "global"
		}
		written, err := harness.Scaffold(targetDir, force)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi harness init: %v\n", err)
			return ExitError
		}
		spec := harness.LoadForProject(root)
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{
				"scope":     scope,
				"directory": targetDir,
				"written":   written,
				"version":   spec.Version,
			})
			return ExitOK
		}
		fmt.Fprintf(c.out(), "Scope:     %s\nDirectory: %s\nVersion:   %s\n", scope, targetDir, spec.Version)
		if len(written) == 0 {
			fmt.Fprintln(c.out(), "Written:   none (existing files preserved; pass --force to overwrite)")
		} else {
			for _, p := range written {
				fmt.Fprintf(c.out(), "  wrote %s\n", p)
			}
		}
		return ExitOK

	case "show":
		spec := harness.LoadForProject(root)
		previewModel := c.resolveModel(cfg, modelRef, nil)
		family := "none"
		if strings.TrimSpace(previewModel) != "" {
			family = harness.ModelFamily(previewModel)
		}
		composed := spec.Compose(harness.ComposeOptions{Model: previewModel, IncludeDefault: true})
		composedPlan := spec.Compose(harness.ComposeOptions{Model: previewModel, PlanMode: true, IncludeDefault: true})
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{
				"version":            spec.Version,
				"globalDir":          spec.GlobalDir,
				"projectDir":         spec.ProjectDir,
				"model":              previewModel,
				"modelFamily":        family,
				"sources":            spec.Sources,
				"spec":               spec,
				"composedPrompt":     composed,
				"composedPlanPrompt": composedPlan,
			})
			return ExitOK
		}
		fmt.Fprintf(c.out(), "Version:     %s\nGlobal Dir:  %s\nProject Dir: %s\nModel:       %s (family: %s)\nSources:\n",
			spec.Version, nonEmptyCLI(spec.GlobalDir, "-"), nonEmptyCLI(spec.ProjectDir, "-"),
			nonEmptyCLI(previewModel, "-"), family)
		for _, src := range spec.Sources {
			if src.Path != "" {
				fmt.Fprintf(c.out(), "  %-18s [%-8s] %s (%s)\n", src.Key, src.Layer, src.Path, src.SHA256)
			} else {
				fmt.Fprintf(c.out(), "  %-18s [%-8s] (%s)\n", src.Key, src.Layer, src.SHA256)
			}
		}
		fmt.Fprintf(c.out(), "\n--- Tier-1 Prompt ---\n%s\n", composed)
		if spec.PlanMode != "" {
			fmt.Fprintf(c.out(), "\n--- Plan Mode Directive ---\n%s\n", spec.PlanMode)
		}
		return ExitOK

	default:
		fmt.Fprintf(c.err(), "usage: affer rsi harness <show|init> [--model <m>] [--global] [--force] [--json]\n")
		return ExitUsage
	}
}

func resolveRSIScopeDirsForRoot(root string, globalOnly bool) (scope, globalDir, projectHarnessDir, targetDir string) {
	globalDir = paths.GlobalHarnessDir()
	projectHarnessDir = paths.ProjectHarnessDir(root)
	if globalOnly {
		return "global", globalDir, projectHarnessDir, globalDir
	}
	return "project", globalDir, projectHarnessDir, projectHarnessDir
}

func (c *CLI) openRSIProposals(cfg *config.Config) (*rsi.ProposalStore, error) {
	return rsi.OpenProposals(paths.SimProposalsPath(c.effectiveDataDir(cfg)))
}

func (c *CLI) cmdRSIPropose(cfg *config.Config, ledger *rsi.Ledger, simIDs []string, classFilter, modelFilter string, limit, maxFiles, maxAddedBytes int, globalOnly, includeProposed, dryRun, asJSON bool) int {
	scope, globalDir, projDir, targetDir := resolveRSIScopeDirsForRoot(projectDir(), globalOnly)
	prop, err := rsi.GenerateProposal(ledger, rsi.ProposeOptions{
		Scope:           scope,
		GlobalDir:       globalDir,
		ProjectDir:      projDir,
		TargetDir:       targetDir,
		SIMIDs:          simIDs,
		Class:           rsi.FailureClass(classFilter),
		ModelFamily:     modelFilter,
		IncludeProposed: includeProposed,
		Bounds: rsi.ProposalBounds{
			MaxEntries:    limit,
			MaxFiles:      maxFiles,
			MaxAddedBytes: maxAddedBytes,
		},
	})
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi propose: %v\n", err)
		return ExitError
	}
	if prop == nil {
		if asJSON {
			fmt.Fprintln(c.out(), `{"created": false, "proposal": null}`)
			return ExitOK
		}
		fmt.Fprintln(c.out(), "no actionable open SIM entries require new Tier-1 harness rules")
		return ExitOK
	}

	if !dryRun {
		ps, err := c.openRSIProposals(cfg)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi propose: %v\n", err)
			return ExitError
		}
		ps.Put(*prop)
		if err := ps.Save(); err != nil {
			fmt.Fprintf(c.err(), "affer rsi propose: %v\n", err)
			return ExitError
		}
	}

	if asJSON {
		enc := json.NewEncoder(c.out())
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"created":  true,
			"dryRun":   dryRun,
			"proposal": prop,
		})
		return ExitOK
	}

	modeTag := "saved pending"
	if dryRun {
		modeTag = "dry-run preview (not saved)"
	}
	fmt.Fprintf(c.out(), "Proposal:  %s [%s]\nScope:     %s (%s)\nBaseline:  %s\nSIM IDs:   %s\nSummary:   %s\n",
		prop.ID, modeTag, prop.Scope, prop.TargetDir, nonEmptyCLI(prop.BaselineVersion, "-"),
		strings.Join(prop.SIMIDs, ", "), prop.Summary)
	for _, ch := range prop.Changes {
		fmt.Fprintf(c.out(), "\n%s\n", ch.Diff)
	}
	if !dryRun {
		fmt.Fprintf(c.out(), "\nNext: affer rsi apply %s [--from-sim]\n", prop.ID)
	}
	return ExitOK
}

func (c *CLI) cmdRSIProposals(cfg *config.Config, positional []string, statusFilter string, limit int, asJSON bool) int {
	ps, err := c.openRSIProposals(cfg)
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi proposals: %v\n", err)
		return ExitError
	}
	action := "list"
	target := ""
	if len(positional) > 0 {
		switch positional[0] {
		case "list", "show":
			action = positional[0]
			if len(positional) > 1 {
				target = positional[1]
			}
		default:
			action = "show"
			target = positional[0]
		}
	}

	switch action {
	case "list":
		if limit <= 0 {
			limit = 20
		}
		items := ps.List(limit, statusFilter)
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{
				"path":      ps.Path(),
				"total":     ps.Count(),
				"proposals": items,
			})
			return ExitOK
		}
		if len(items) == 0 {
			fmt.Fprintf(c.out(), "no proposals in %s (run `affer rsi propose` or `affer rsi loop`)\n", ps.Path())
			return ExitOK
		}
		fmt.Fprintf(c.out(), "Proposals: %s (%d total)\n", ps.Path(), ps.Count())
		for _, p := range items {
			verSpan := nonEmptyCLI(p.BaselineVersion, "-")
			if p.CandidateVersion != "" {
				verSpan += " -> " + p.CandidateVersion
			}
			if p.RestoredVersion != "" {
				verSpan += " (restored " + p.RestoredVersion + ")"
			}
			fmt.Fprintf(c.out(), "%s  [%-11s]  %-7s  %s  sim=%d  %s\n",
				p.ID, p.Status, p.Scope, verSpan, len(p.SIMIDs), p.Summary)
		}
		return ExitOK

	case "show":
		if target == "" {
			fmt.Fprintln(c.err(), "usage: affer rsi proposals show <id|prefix> [--json]")
			return ExitUsage
		}
		p, err := ps.Find(target)
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi proposals: %v\n", err)
			return ExitError
		}
		if asJSON {
			enc := json.NewEncoder(c.out())
			enc.SetIndent("", "  ")
			_ = enc.Encode(p)
			return ExitOK
		}
		fmt.Fprintf(c.out(), "ID:        %s\nStatus:    %s\nScope:     %s (%s)\nCreated:   %s\nUpdated:   %s\nBaseline:  %s\nCandidate: %s\nSIM IDs:   %s\nSummary:   %s\n",
			p.ID, p.Status, p.Scope, p.TargetDir, formatUnixMs(p.CreatedAt), formatUnixMs(p.UpdatedAt),
			nonEmptyCLI(p.BaselineVersion, "-"), nonEmptyCLI(p.CandidateVersion, "-"),
			strings.Join(p.SIMIDs, ", "), p.Summary)
		if p.RestoredVersion != "" {
			fmt.Fprintf(c.out(), "Restored:  %s\n", p.RestoredVersion)
		}
		if p.Rationale != "" {
			fmt.Fprintf(c.out(), "Rationale: %s\n", p.Rationale)
		}
		if p.Note != "" {
			fmt.Fprintf(c.out(), "Note:      %s\n", p.Note)
		}
		if p.EvalSummary != nil {
			fmt.Fprintf(c.out(), "Eval Gate: passed=%v (%d/%d · %.1f%% · delta %+.1f%% · signals=%d)\n",
				p.EvalSummary.GatePassed, p.EvalSummary.PassedCases, p.EvalSummary.TotalCases,
				p.EvalSummary.PassRate*100, p.EvalSummary.DeltaPassRate*100, p.EvalSummary.SignalCount)
		}
		for _, ch := range p.Changes {
			fmt.Fprintf(c.out(), "\n%s\n", ch.Diff)
		}
		return ExitOK
	}
	return ExitUsage
}

func (c *CLI) cmdRSIApply(cfg *config.Config, ledger *rsi.Ledger, positional, simIDs []string, maxFiles, maxAddedBytes int, globalOnly, fromSIM, noVerify, noRecord, noFail, dryRun, asJSON bool) int {
	ps, err := c.openRSIProposals(cfg)
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi apply: %v\n", err)
		return ExitError
	}
	scope, globalDir, projDir, targetDir := resolveRSIScopeDirsForRoot(projectDir(), globalOnly)

	var prop *rsi.Proposal
	if len(positional) > 0 {
		prop, err = ps.Find(positional[0])
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi apply: %v\n", err)
			return ExitError
		}
	} else if len(simIDs) > 0 {
		prop, err = rsi.GenerateProposal(ledger, rsi.ProposeOptions{
			Scope:      scope,
			GlobalDir:  globalDir,
			ProjectDir: projDir,
			TargetDir:  targetDir,
			SIMIDs:     simIDs,
			Bounds: rsi.ProposalBounds{
				MaxFiles:      maxFiles,
				MaxAddedBytes: maxAddedBytes,
			},
		})
		if err != nil {
			fmt.Fprintf(c.err(), "affer rsi apply: %v\n", err)
			return ExitError
		}
		if prop == nil {
			fmt.Fprintln(c.out(), "no new harness changes needed for selected SIM entries")
			return ExitOK
		}
	} else {
		prop, err = ps.LatestByStatus(rsi.ProposalPending)
		if err != nil {
			fmt.Fprintln(c.err(), "affer rsi apply: no pending proposal found (run `affer rsi propose` or `affer rsi loop`)")
			return ExitError
		}
	}

	histPath := paths.SimEvalHistoryPath(c.effectiveDataDir(cfg))
	res, err := rsi.ApplyProposal(ledger, ps, prop, rsi.ApplyOptions{
		GlobalDir:     globalDir,
		ProjectDir:    projDir,
		TargetDir:     targetDir,
		IncludeSIM:    fromSIM,
		SkipVerify:    noVerify,
		DryRun:        dryRun,
		HistoryPath:   histPath,
		RecordHistory: !noRecord,
		Bounds: rsi.ProposalBounds{
			MaxFiles:      maxFiles,
			MaxAddedBytes: maxAddedBytes,
		},
	})
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi apply: %v\n", err)
		return ExitError
	}

	if asJSON {
		enc := json.NewEncoder(c.out())
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		if res.RolledBack && !noFail {
			return ExitError
		}
		return ExitOK
	}

	printLoopStep(c.out(), res)
	if res.RolledBack && !noFail {
		return ExitError
	}
	return ExitOK
}

func (c *CLI) cmdRSIRollback(cfg *config.Config, ledger *rsi.Ledger, positional []string, force, keepSIM, asJSON bool) int {
	ps, err := c.openRSIProposals(cfg)
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi rollback: %v\n", err)
		return ExitError
	}
	_, globalDir, projDir, _ := resolveRSIScopeDirsForRoot(projectDir(), false)
	idOrPrefix := ""
	if len(positional) > 0 {
		idOrPrefix = positional[0]
	}
	res, err := rsi.RollbackProposal(ledger, ps, idOrPrefix, rsi.RollbackOptions{
		GlobalDir:     globalDir,
		ProjectDir:    projDir,
		Force:         force,
		KeepSIMStatus: keepSIM,
	})
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi rollback: %v\n", err)
		return ExitError
	}
	if asJSON {
		enc := json.NewEncoder(c.out())
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return ExitOK
	}
	fmt.Fprintf(c.out(), "Rolled Back: %s\nVersion:     %s -> %s\n",
		res.Proposal.ID, nonEmptyCLI(res.PreviousVersion, "-"), res.RestoredVersion)
	for _, f := range res.RestoredFiles {
		fmt.Fprintf(c.out(), "  restored %s\n", f)
	}
	for _, f := range res.RemovedFiles {
		fmt.Fprintf(c.out(), "  removed  %s\n", f)
	}
	return ExitOK
}

func (c *CLI) cmdRSILoop(cfg *config.Config, ledger *rsi.Ledger, simIDs []string, classFilter, modelFilter string, limit, maxFiles, maxAddedBytes, iterations int, globalOnly, includeProposed, harvestFirst, allProjects, includeArchived, fromSIM, noVerify, noRecord, noFail, dryRun, asJSON bool) int {
	ps, err := c.openRSIProposals(cfg)
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi loop: %v\n", err)
		return ExitError
	}
	var st *store.Store
	if harvestFirst {
		st, err = store.Open(dbPath(cfg))
		if err != nil {
			fmt.Fprintf(c.err(), "affer: cannot open database: %v\n", err)
			return ExitError
		}
		defer st.Close()
	}

	root := projectDir()
	scope, globalDir, projDir, targetDir := resolveRSIScopeDirsForRoot(root, globalOnly)
	histPath := paths.SimEvalHistoryPath(c.effectiveDataDir(cfg))

	rep, err := rsi.RunLoop(ledger, ps, rsi.LoopOptions{
		Propose: rsi.ProposeOptions{
			Scope:           scope,
			GlobalDir:       globalDir,
			ProjectDir:      projDir,
			TargetDir:       targetDir,
			SIMIDs:          simIDs,
			Class:           rsi.FailureClass(classFilter),
			ModelFamily:     modelFilter,
			IncludeProposed: includeProposed,
			Bounds: rsi.ProposalBounds{
				MaxEntries:    limit,
				MaxFiles:      maxFiles,
				MaxAddedBytes: maxAddedBytes,
			},
		},
		IncludeSIM:    fromSIM,
		SkipVerify:    noVerify,
		DryRun:        dryRun,
		HistoryPath:   histPath,
		RecordHistory: !noRecord,
		MaxIterations: iterations,
		Store:         st,
		Harvest: rsi.HarvestOptions{
			ProjectDir:      root,
			AllProjects:     allProjects,
			IncludeArchived: includeArchived,
		},
	})
	if err != nil {
		fmt.Fprintf(c.err(), "affer rsi loop: %v\n", err)
		return ExitError
	}

	if asJSON {
		enc := json.NewEncoder(c.out())
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		if rep.RollbackCount > 0 && rep.PromotedCount == 0 && !noFail {
			return ExitError
		}
		return ExitOK
	}

	if rep.HarvestReport != nil {
		fmt.Fprintf(c.out(), "Harvest:   scanned=%d signals=%d created=%d updated=%d\n",
			rep.HarvestReport.SessionsScanned, rep.HarvestReport.SignalsFound,
			rep.HarvestReport.EntriesCreated, rep.HarvestReport.EntriesUpdated)
	}
	for i := range rep.Steps {
		printLoopStep(c.out(), &rep.Steps[i])
	}
	fmt.Fprintf(c.out(), "Loop Done: promoted=%d rolled_back=%d reason=%s version=%s\n",
		rep.PromotedCount, rep.RollbackCount, rep.StopReason, nonEmptyCLI(rep.FinalVersion, "-"))

	if rep.RollbackCount > 0 && rep.PromotedCount == 0 && !noFail {
		return ExitError
	}
	return ExitOK
}

func printLoopStep(w interface{ Write([]byte) (int, error) }, res *rsi.LoopStepResult) {
	status := "PROMOTED"
	if res.DryRun && res.Promoted {
		status = "DRY-RUN PASS"
	} else if res.DryRun && res.RolledBack {
		status = "DRY-RUN WOULD ROLLBACK"
	} else if res.RolledBack {
		status = "ROLLED BACK"
	} else if res.Proposal.Status == rsi.ProposalApplied {
		status = "APPLIED (unverified)"
	}
	fmt.Fprintf(w, "Proposal:  %s [%s]\nVersion:   %s -> %s\nSIM IDs:   %s\nSummary:   %s\n",
		res.Proposal.ID, status, nonEmptyCLI(res.BaselineVersion, "-"), nonEmptyCLI(res.FinalVersion, "-"),
		strings.Join(res.Proposal.SIMIDs, ", "), res.Proposal.Summary)
	if res.EvalReport != nil {
		ev := res.EvalReport
		fmt.Fprintf(w, "Eval Gate: %d/%d passed (%.1f%% · baseline %.1f%% · delta %+.1f%% · signals=%d)\n",
			ev.PassedCases, ev.TotalCases, ev.PassRate*100, ev.BaselinePassRate*100, ev.DeltaPassRate*100, ev.SignalCount)
		if len(ev.ImprovedCases) > 0 {
			fmt.Fprintf(w, "Improved:  %s\n", strings.Join(ev.ImprovedCases, ", "))
		}
		if len(ev.RegressedCases) > 0 {
			fmt.Fprintf(w, "Regressed: %s\n", strings.Join(ev.RegressedCases, ", "))
		}
	}
	if res.FailureReason != "" {
		fmt.Fprintf(w, "Reason:    %s\n", res.FailureReason)
	}
}

func formatUnixMs(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04:05")
}

func truncateCLI(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

func nonEmptyCLI(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
