package rsi

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/harness"
	"github.com/affer-dev/affer/internal/tools"
)

// Proposal lifecycle states.
const (
	ProposalPending    = "pending"
	ProposalApplied    = "applied"
	ProposalVerified   = "verified"
	ProposalRolledBack = "rolled_back"
	ProposalRejected   = "rejected"
)

const (
	defaultMaxProposalEntries = 3
	defaultMaxProposalFiles   = 4
	defaultMaxAddedBytes      = 4096
	hardMaxAddedBytes         = 16384
	guardrailHeading          = "## Learned Harness Guardrails"
	planGuardrailHeading      = "## Plan Mode Guardrails"
)

var reSafeModelFamily = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// FilePatch captures one bounded Tier-1 harness file edit plus its exact pre-apply snapshot.
type FilePatch struct {
	RelPath       string   `json:"relPath"`
	ExistedBefore bool     `json:"existedBefore"`
	BeforeContent string   `json:"beforeContent,omitempty"`
	AfterContent  string   `json:"afterContent"`
	Diff          string   `json:"diff,omitempty"`
	RulesAdded    []string `json:"rulesAdded,omitempty"`
	ExpectedTerms []string `json:"expectedTerms,omitempty"`
	SIMIDs        []string `json:"simIDs,omitempty"`
	Models        []string `json:"models,omitempty"`
	PlanModeOnly  bool     `json:"planModeOnly,omitempty"`
}

// EvalSummary records compact gate verification metrics for a proposal.
type EvalSummary struct {
	Timestamp        int64    `json:"timestamp"`
	TotalCases       int      `json:"totalCases"`
	PassedCases      int      `json:"passedCases"`
	FailedCases      int      `json:"failedCases"`
	PassRate         float64  `json:"passRate"`
	BaselinePassRate float64  `json:"baselinePassRate,omitempty"`
	DeltaPassRate    float64  `json:"deltaPassRate,omitempty"`
	SignalCount      int      `json:"signalCount"`
	GatePassed       bool     `json:"gatePassed"`
	ImprovedCases    []string `json:"improvedCases,omitempty"`
	RegressedCases   []string `json:"regressedCases,omitempty"`
	FailureReasons   []string `json:"failureReasons,omitempty"`
}

// Proposal is a reversible, bounded Tier-1 harness edit derived from SIM entries.
type Proposal struct {
	ID               string         `json:"id"`
	CreatedAt        int64          `json:"createdAt"`
	UpdatedAt        int64          `json:"updatedAt"`
	Status           string         `json:"status"`
	Scope            string         `json:"scope"` // project | global
	TargetDir        string         `json:"targetDir"`
	BaselineVersion  string         `json:"baselineVersion,omitempty"`
	CandidateVersion string         `json:"candidateVersion,omitempty"`
	RestoredVersion  string         `json:"restoredVersion,omitempty"`
	SIMIDs           []string       `json:"simIDs,omitempty"`
	FailureClasses   []FailureClass `json:"failureClasses,omitempty"`
	Summary          string         `json:"summary"`
	Rationale        string         `json:"rationale,omitempty"`
	Changes          []FilePatch    `json:"changes"`
	EvalSummary      *EvalSummary   `json:"evalSummary,omitempty"`
	Note             string         `json:"note,omitempty"`
}

// ProposalBounds caps how wide or large a single RSI proposal can be.
type ProposalBounds struct {
	MaxEntries    int
	MaxFiles      int
	MaxAddedBytes int
}

// ProposeOptions configures deterministic proposal synthesis from a SIM Ledger.
type ProposeOptions struct {
	Scope           string // project | global
	GlobalDir       string
	ProjectDir      string
	TargetDir       string
	SIMIDs          []string
	Class           FailureClass
	ModelFamily     string
	IncludeProposed bool
	Bounds          ProposalBounds
}

// ProposalStore persists RSI proposals cleanly in JSONL format.
type ProposalStore struct {
	path      string
	proposals map[string]*Proposal
}

// OpenProposals loads saved proposals from JSONL (empty store if missing).
func OpenProposals(path string) (*ProposalStore, error) {
	ps := &ProposalStore{
		path:      path,
		proposals: make(map[string]*Proposal),
	}
	if strings.TrimSpace(path) == "" {
		return ps, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return ps, nil
	}
	if err != nil {
		return nil, fmt.Errorf("rsi: open proposals: %w", err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var p Proposal
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			return nil, fmt.Errorf("rsi: parse proposal line %d: %w", lineNo, err)
		}
		if p.ID != "" {
			ps.proposals[p.ID] = &p
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("rsi: scan proposals: %w", err)
	}
	return ps, nil
}

// Path returns the backing JSONL path.
func (ps *ProposalStore) Path() string { return ps.path }

// Count returns total stored proposals.
func (ps *ProposalStore) Count() int { return len(ps.proposals) }

// Put inserts or replaces a proposal record in memory.
func (ps *ProposalStore) Put(p Proposal) {
	cp := cloneProposal(p)
	ps.proposals[cp.ID] = &cp
}

// List returns proposals sorted newest-first, optionally filtered by status and capped by limit.
func (ps *ProposalStore) List(limit int, status string) []Proposal {
	statusFilter := strings.ToLower(strings.TrimSpace(status))
	var out []Proposal
	for _, p := range ps.proposals {
		if statusFilter != "" && strings.ToLower(p.Status) != statusFilter {
			continue
		}
		out = append(out, cloneProposal(*p))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Find locates one proposal by exact ID or unique prefix.
func (ps *ProposalStore) Find(idOrPrefix string) (*Proposal, error) {
	q := strings.TrimSpace(idOrPrefix)
	if q == "" {
		return nil, fmt.Errorf("proposal id required")
	}
	if p, ok := ps.proposals[q]; ok {
		cp := cloneProposal(*p)
		return &cp, nil
	}
	var matches []*Proposal
	for _, p := range ps.proposals {
		if strings.HasPrefix(p.ID, q) {
			matches = append(matches, p)
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("proposal %q not found", idOrPrefix)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("proposal prefix %q is ambiguous (%d matches)", idOrPrefix, len(matches))
	}
	cp := cloneProposal(*matches[0])
	return &cp, nil
}

// LatestByStatus returns the most recent proposal matching any of statuses.
func (ps *ProposalStore) LatestByStatus(statuses ...string) (*Proposal, error) {
	allowed := make(map[string]bool, len(statuses))
	for _, s := range statuses {
		allowed[strings.ToLower(strings.TrimSpace(s))] = true
	}
	all := ps.List(0, "")
	for _, p := range all {
		if allowed[strings.ToLower(p.Status)] {
			cp := cloneProposal(p)
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("no proposal found with status %s", strings.Join(statuses, "|"))
}

// Save atomically persists all proposals to JSONL.
func (ps *ProposalStore) Save() error {
	if strings.TrimSpace(ps.path) == "" {
		return nil
	}
	all := ps.List(0, "")
	return writeFileAtomic(ps.path, func(w io.Writer) error {
		bw := bufio.NewWriter(w)
		for _, p := range all {
			b, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if _, err := bw.Write(b); err != nil {
				return err
			}
			if err := bw.WriteByte('\n'); err != nil {
				return err
			}
		}
		return bw.Flush()
	})
}

func cloneProposal(p Proposal) Proposal {
	p.SIMIDs = slices.Clone(p.SIMIDs)
	p.FailureClasses = slices.Clone(p.FailureClasses)
	changes := make([]FilePatch, len(p.Changes))
	for i, c := range p.Changes {
		c.RulesAdded = slices.Clone(c.RulesAdded)
		c.ExpectedTerms = slices.Clone(c.ExpectedTerms)
		c.SIMIDs = slices.Clone(c.SIMIDs)
		c.Models = slices.Clone(c.Models)
		changes[i] = c
	}
	p.Changes = changes
	if p.EvalSummary != nil {
		es := *p.EvalSummary
		es.ImprovedCases = slices.Clone(es.ImprovedCases)
		es.RegressedCases = slices.Clone(es.RegressedCases)
		es.FailureReasons = slices.Clone(es.FailureReasons)
		p.EvalSummary = &es
	}
	return p
}

// GenerateProposal synthesizes one bounded, reversible Tier-1 harness proposal
// from open (or selected) SIM entries without mutating files on disk.
func GenerateProposal(ledger *Ledger, opts ProposeOptions) (*Proposal, error) {
	if ledger == nil {
		return nil, fmt.Errorf("rsi propose: ledger is required")
	}
	bounds := normalizeProposalBounds(opts.Bounds)
	targetDir := strings.TrimSpace(opts.TargetDir)
	scope := strings.ToLower(strings.TrimSpace(opts.Scope))
	if scope == "" {
		scope = "project"
	}
	if targetDir == "" {
		if scope == "global" {
			targetDir = strings.TrimSpace(opts.GlobalDir)
		} else {
			targetDir = strings.TrimSpace(opts.ProjectDir)
		}
	}
	if targetDir == "" {
		return nil, fmt.Errorf("rsi propose: target harness directory is required")
	}

	candidates, err := selectProposalEntries(ledger, opts, bounds.MaxEntries)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	baseSpec := harness.Load(opts.GlobalDir, opts.ProjectDir)

	type patchAcc struct {
		relPath       string
		heading       string
		existedBefore bool
		beforeRaw     string
		working       string
		rulesAdded    []string
		expectedTerms []string
		simIDs        []string
		models        []string
		planOnly      bool
	}
	byFile := make(map[string]*patchAcc)
	var fileOrder []string
	var usedSIMIDs []string
	var classes []FailureClass
	var rationales []string

	for _, e := range candidates {
		rule := synthesizeRule(e)
		if err := ValidateHarnessRelPath(rule.relPath); err != nil {
			continue
		}
		acc, ok := byFile[rule.relPath]
		if !ok {
			if len(fileOrder) >= bounds.MaxFiles {
				continue
			}
			existed, raw, seed := readTargetSeed(targetDir, rule.relPath, baseSpec)
			acc = &patchAcc{
				relPath:       rule.relPath,
				heading:       rule.heading,
				existedBefore: existed,
				beforeRaw:     raw,
				working:       seed,
				planOnly:      rule.planOnly,
			}
			byFile[rule.relPath] = acc
			fileOrder = append(fileOrder, rule.relPath)
		}

		updated, added := mergeGuardrailRule(acc.working, acc.heading, rule.tag, rule.body)
		if !added {
			continue
		}
		acc.working = updated
		acc.rulesAdded = append(acc.rulesAdded, "["+rule.tag+"] "+rule.body)
		acc.expectedTerms = appendCappedUnique(acc.expectedTerms, rule.verifyTerm, 16)
		acc.simIDs = appendCappedUnique(acc.simIDs, e.ID, 32)
		sampleModel := sampleModelForEntry(e)
		if sampleModel != "" {
			acc.models = appendCappedUnique(acc.models, sampleModel, 8)
		}
		usedSIMIDs = appendCappedUnique(usedSIMIDs, e.ID, 32)
		if !slices.Contains(classes, e.FailureClass) {
			classes = append(classes, e.FailureClass)
		}
		rationales = append(rationales, fmt.Sprintf("%s (%s/%s, x%d): %s",
			e.ID, e.FailureClass, nonEmpty(e.ModelFamily, "all"), e.Occurrences, rule.rationale))
	}

	var changes []FilePatch
	for _, rel := range fileOrder {
		acc := byFile[rel]
		if len(acc.rulesAdded) == 0 {
			continue
		}
		after := ensureTrailingNewline(acc.working)
		if acc.existedBefore && after == acc.beforeRaw {
			continue
		}
		diff := tools.UnifiedDiff(acc.beforeRaw, after, rel)
		changes = append(changes, FilePatch{
			RelPath:       rel,
			ExistedBefore: acc.existedBefore,
			BeforeContent: acc.beforeRaw,
			AfterContent:  after,
			Diff:          diff,
			RulesAdded:    acc.rulesAdded,
			ExpectedTerms: acc.expectedTerms,
			SIMIDs:        acc.simIDs,
			Models:        acc.models,
			PlanModeOnly:  acc.planOnly,
		})
	}
	if len(changes) == 0 {
		return nil, nil
	}

	now := time.Now().UnixMilli()
	prop := &Proposal{
		ID:              proposalID(targetDir, usedSIMIDs, changes, time.Now().UnixNano()),
		CreatedAt:       now,
		UpdatedAt:       now,
		Status:          ProposalPending,
		Scope:           scope,
		TargetDir:       targetDir,
		BaselineVersion: baseSpec.Version,
		SIMIDs:          usedSIMIDs,
		FailureClasses:  classes,
		Summary:         summarizeProposal(changes, usedSIMIDs),
		Rationale:       strings.Join(rationales, "; "),
		Changes:         changes,
	}
	if err := ValidateProposalBounds(prop, bounds); err != nil {
		return nil, err
	}
	return prop, nil
}

// ValidateHarnessRelPath confines editable proposal files strictly to allowlisted Tier-1 specs.
func ValidateHarnessRelPath(rel string) error {
	norm := filepath.ToSlash(strings.TrimSpace(rel))
	if norm == "" || strings.HasPrefix(norm, "/") || strings.Contains(norm, "..") || strings.Contains(norm, ":") {
		return fmt.Errorf("unsafe harness path %q", rel)
	}
	switch norm {
	case "base.md", "plan.md", "tools.md", "recovery.md":
		return nil
	}
	if strings.HasPrefix(norm, "models/") && strings.HasSuffix(norm, ".md") {
		fam := strings.TrimSuffix(strings.TrimPrefix(norm, "models/"), ".md")
		if reSafeModelFamily.MatchString(fam) {
			return nil
		}
	}
	return fmt.Errorf("path %q is outside bounded Tier-1 harness files", rel)
}

// ValidateProposalBounds checks safety invariants, file allowlists, and patch size caps.
func ValidateProposalBounds(p *Proposal, bounds ProposalBounds) error {
	if p == nil || len(p.Changes) == 0 {
		return fmt.Errorf("rsi proposal contains no file changes")
	}
	b := normalizeProposalBounds(bounds)
	if len(p.Changes) > b.MaxFiles {
		return fmt.Errorf("rsi proposal touches %d files (max %d)", len(p.Changes), b.MaxFiles)
	}
	addedBytes := 0
	for _, ch := range p.Changes {
		if err := ValidateHarnessRelPath(ch.RelPath); err != nil {
			return err
		}
		if err := validateHarnessInvariant(ch.RelPath, ch.AfterContent); err != nil {
			return err
		}
		if delta := len(ch.AfterContent) - len(ch.BeforeContent); delta > 0 {
			addedBytes += delta
		}
	}
	if addedBytes > b.MaxAddedBytes {
		return fmt.Errorf("rsi proposal adds %d bytes (max %d)", addedBytes, b.MaxAddedBytes)
	}
	return nil
}

func normalizeProposalBounds(b ProposalBounds) ProposalBounds {
	if b.MaxEntries <= 0 {
		b.MaxEntries = defaultMaxProposalEntries
	}
	if b.MaxFiles <= 0 {
		b.MaxFiles = defaultMaxProposalFiles
	}
	if b.MaxAddedBytes <= 0 {
		b.MaxAddedBytes = defaultMaxAddedBytes
	} else if b.MaxAddedBytes > hardMaxAddedBytes {
		b.MaxAddedBytes = hardMaxAddedBytes
	}
	return b
}

func validateHarnessInvariant(relPath, content string) error {
	norm := filepath.ToSlash(strings.TrimSpace(relPath))
	trimmed := strings.TrimSpace(content)
	switch norm {
	case "base.md":
		if trimmed == "" {
			return fmt.Errorf("base.md invariant failed: Tier-1 base prompt cannot be empty")
		}
	case "plan.md":
		if !strings.Contains(strings.ToUpper(trimmed), "PLAN MODE ACTIVE") {
			return fmt.Errorf("plan.md invariant failed: read-only PLAN MODE ACTIVE marker must be preserved")
		}
	}
	return nil
}

func selectProposalEntries(ledger *Ledger, opts ProposeOptions, maxEntries int) ([]SIMEntry, error) {
	if len(opts.SIMIDs) > 0 {
		var selected []SIMEntry
		seen := make(map[string]bool)
		for _, id := range opts.SIMIDs {
			e, err := ledger.Find(id)
			if err != nil {
				return nil, err
			}
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			selected = append(selected, *e)
		}
		return selected, nil
	}

	all := ledger.Entries(FilterOptions{
		Class:       opts.Class,
		ModelFamily: opts.ModelFamily,
	})
	var selected []SIMEntry
	for _, e := range all {
		switch e.Status {
		case StatusOpen:
		case StatusProposed:
			if !opts.IncludeProposed {
				continue
			}
		default:
			continue
		}
		selected = append(selected, e)
		if maxEntries > 0 && len(selected) >= maxEntries {
			break
		}
	}
	return selected, nil
}

type synthesizedRule struct {
	relPath    string
	heading    string
	tag        string
	body       string
	verifyTerm string
	rationale  string
	planOnly   bool
}

func synthesizeRule(e SIMEntry) synthesizedRule {
	tool := strings.ToLower(strings.TrimSpace(e.Tool))
	sigLower := strings.ToLower(e.Signature)
	traceLower := strings.ToLower(e.SampleTrace)
	fam := strings.ToLower(strings.TrimSpace(e.ModelFamily))
	hasConcreteFam := isConcreteModelFamily(fam)

	switch e.FailureClass {
	case FailureInvalidToolArgs:
		rel := "tools.md"
		if hasConcreteFam {
			rel = "models/" + fam + ".md"
		}
		if strings.Contains(e.SampleTrace, "}{") {
			return synthesizedRule{
				relPath:    rel,
				heading:    guardrailHeading,
				tag:        e.ID,
				body:       fmt.Sprintf("Emit exactly one valid JSON object per tool invocation (never concatenate JSON blocks like `}{`, e.g. on `%s`); invoke parallel reads as separate tool calls.", nonEmpty(tool, "tool")),
				verifyTerm: "never concatenate JSON blocks",
				rationale:  "prevent concatenated invalid JSON arguments",
			}
		}
		return synthesizedRule{
			relPath:    rel,
			heading:    guardrailHeading,
			tag:        e.ID,
			body:       fmt.Sprintf("Validate `%s` arguments strictly against its parameter schema and send one well-formed JSON object per call.", nonEmpty(tool, "tool")),
			verifyTerm: "well-formed JSON object per call",
			rationale:  "enforce valid JSON arguments per tool call",
		}

	case FailurePlanModeDenial:
		return synthesizedRule{
			relPath:    "plan.md",
			heading:    planGuardrailHeading,
			tag:        e.ID,
			body:       fmt.Sprintf("Do not attempt `%s` or any state-changing command while Plan Mode is active; inspect with `read`, `ls`, `glob`, or `grep` only.", nonEmpty(tool, "mutating tools")),
			verifyTerm: "while Plan Mode is active",
			rationale:  "avoid plan-mode mutating tool denials",
			planOnly:   true,
		}

	case FailureToolError:
		switch {
		case tool == "ls" && (strings.Contains(sigLower, "is a file") || strings.Contains(sigLower, "not a directory")):
			return synthesizedRule{
				relPath:    "tools.md",
				heading:    guardrailHeading,
				tag:        e.ID,
				body:       "Pass a directory path (not a file path) to `ls`; call `read` directly when inspecting a known file.",
				verifyTerm: "Pass a directory path",
				rationale:  "stop calling ls on file paths",
			}
		case (tool == "grep" || tool == "read" || tool == "glob") &&
			(strings.Contains(sigLower, "cannot find the path") || strings.Contains(sigLower, "no such file") || strings.Contains(traceLower, `\c\users`) || strings.Contains(traceLower, "/c/")):
			return synthesizedRule{
				relPath:    "tools.md",
				heading:    guardrailHeading,
				tag:        e.ID,
				body:       fmt.Sprintf("Pass clean workspace-relative paths to `%s` (avoid MSYS/POSIX `/c/...` prefixes on Windows) and list parent directories with `ls` or `glob` before retrying missing paths.", tool),
				verifyTerm: "clean workspace-relative paths",
				rationale:  "avoid malformed POSIX/non-existent paths in file tools",
			}
		case tool == "bash" && strings.Contains(sigLower, "timed out"):
			rel := "tools.md"
			if hasConcreteFam {
				rel = "models/" + fam + ".md"
			}
			return synthesizedRule{
				relPath:    rel,
				heading:    guardrailHeading,
				tag:        e.ID,
				body:       "Scope `bash` commands narrowly to the workspace root and avoid unbounded recursive scans (`du`, `find /`, `grep -R`) that exceed command timeouts.",
				verifyTerm: "avoid unbounded recursive scans",
				rationale:  "prevent bash command timeouts",
			}
		case tool == "bash" && (strings.Contains(sigLower, "wsl") || strings.Contains(traceLower, "command not found")):
			return synthesizedRule{
				relPath:    "tools.md",
				heading:    guardrailHeading,
				tag:        e.ID,
				body:       "Verify binary availability or prefer built-in tools (`read`, `ls`, `glob`, `grep`) before assuming Linux/WSL commands exist in `bash`.",
				verifyTerm: "prefer built-in tools",
				rationale:  "prevent missing shell command failures",
			}
		default:
			return synthesizedRule{
				relPath:    "tools.md",
				heading:    guardrailHeading,
				tag:        e.ID,
				body:       fmt.Sprintf("Verify `%s` preconditions and valid workspace paths before execution (addressing `%s`).", nonEmpty(tool, "tool"), truncateText(e.Signature, 72)),
				verifyTerm: "Verify `" + nonEmpty(tool, "tool") + "` preconditions",
				rationale:  "prevent recurring tool execution error",
			}
		}

	case FailureToolLoop:
		return synthesizedRule{
			relPath:    "recovery.md",
			heading:    guardrailHeading,
			tag:        e.ID,
			body:       fmt.Sprintf("After repeated failures or identical calls to `%s`, change parameters or inspect workspace state with another tool rather than repeating the same call.", nonEmpty(tool, "tool")),
			verifyTerm: "rather than repeating the same call",
			rationale:  "break repeated tool error/call loops",
		}

	case FailurePermissionDenial:
		return synthesizedRule{
			relPath:    "recovery.md",
			heading:    guardrailHeading,
			tag:        e.ID,
			body:       fmt.Sprintf("When `%s` is blocked by permissions, do not re-issue the exact denied invocation; ask cleanly or use an allowed read-only alternative.", nonEmpty(tool, "a tool")),
			verifyTerm: "do not re-issue the exact denied invocation",
			rationale:  "avoid repeating permission-denied actions",
		}

	case FailureHookBlock:
		return synthesizedRule{
			relPath:    "recovery.md",
			heading:    guardrailHeading,
			tag:        e.ID,
			body:       "When a hook blocks completion or tool execution, fix the underlying constraint surfaced in `[Stop Hook Feedback]` or tool output before continuing.",
			verifyTerm: "fix the underlying constraint",
			rationale:  "resolve hook constraints instead of retrying blindly",
		}

	case FailureFinishError:
		if strings.Contains(sigLower, "max_tokens") {
			return synthesizedRule{
				relPath:    "recovery.md",
				heading:    guardrailHeading,
				tag:        e.ID,
				body:       "Keep outputs concise and avoid dumping large files verbatim so responses finish cleanly within model output token limits.",
				verifyTerm: "within model output token limits",
				rationale:  "avoid max_tokens output truncation",
			}
		}
		return synthesizedRule{
			relPath:    "recovery.md",
			heading:    guardrailHeading,
			tag:        e.ID,
			body:       "Keep tool calls atomic and verify incomplete/interrupted outputs before finishing a turn.",
			verifyTerm: "Keep tool calls atomic",
			rationale:  "harden turn completion around partial failures",
		}

	default:
		return synthesizedRule{
			relPath:    "recovery.md",
			heading:    guardrailHeading,
			tag:        e.ID,
			body:       nonEmpty(e.Hypothesis, "Verify tool inputs and workspace state cleanly before retrying failed steps."),
			verifyTerm: nonEmpty(truncateText(e.Hypothesis, 36), "Verify tool inputs"),
			rationale:  "address recorded harness friction",
		}
	}
}

func readTargetSeed(targetDir, relPath string, baseSpec *harness.Spec) (existed bool, beforeRaw string, working string) {
	full := filepath.Join(targetDir, filepath.FromSlash(relPath))
	if data, err := os.ReadFile(full); err == nil {
		raw := strings.ReplaceAll(string(data), "\r\n", "\n")
		return true, raw, raw
	}
	if baseSpec == nil {
		return false, "", ""
	}
	switch filepath.ToSlash(relPath) {
	case "base.md":
		if strings.TrimSpace(baseSpec.Base) != "" {
			return false, "", baseSpec.Base + "\n"
		}
	case "plan.md":
		if strings.TrimSpace(baseSpec.PlanMode) != "" {
			return false, "", baseSpec.PlanMode + "\n"
		}
	case "tools.md":
		if strings.TrimSpace(baseSpec.Tools) != "" {
			return false, "", baseSpec.Tools + "\n"
		}
	case "recovery.md":
		if strings.TrimSpace(baseSpec.Recovery) != "" {
			return false, "", baseSpec.Recovery + "\n"
		}
	default:
		if strings.HasPrefix(relPath, "models/") && strings.HasSuffix(relPath, ".md") {
			fam := strings.TrimSuffix(strings.TrimPrefix(relPath, "models/"), ".md")
			if hint := strings.TrimSpace(baseSpec.ModelHints[fam]); hint != "" {
				return false, "", hint + "\n"
			}
		}
	}
	return false, "", ""
}

func mergeGuardrailRule(existing, heading, tag, body string) (string, bool) {
	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	marker := "[" + tag + "]"
	if strings.Contains(norm, marker) || strings.Contains(norm, body) {
		return existing, false
	}
	bullet := "- " + marker + " " + body
	trimmed := strings.TrimRight(norm, " \t\n")
	if trimmed == "" {
		return heading + "\n\n" + bullet + "\n", true
	}

	idx := strings.Index(trimmed, heading)
	if idx < 0 {
		return trimmed + "\n\n" + heading + "\n\n" + bullet + "\n", true
	}

	// Insert before the next ## heading after guardrail heading so user trailing sections stay intact.
	afterHeading := idx + len(heading)
	rest := trimmed[afterHeading:]
	if nextIdx := strings.Index(rest, "\n## "); nextIdx >= 0 {
		insertAt := afterHeading + nextIdx
		head := strings.TrimRight(trimmed[:insertAt], "\n")
		tail := strings.TrimLeft(trimmed[insertAt:], "\n")
		return head + "\n" + bullet + "\n\n" + tail + "\n", true
	}
	return trimmed + "\n" + bullet + "\n", true
}

func ensureTrailingNewline(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

func isConcreteModelFamily(fam string) bool {
	fam = strings.ToLower(strings.TrimSpace(fam))
	return fam != "" && fam != "unknown" && reSafeModelFamily.MatchString(fam)
}

func sampleModelForEntry(e SIMEntry) string {
	for _, m := range e.ModelsSeen {
		if strings.Contains(m, "/") {
			return m
		}
	}
	if isConcreteModelFamily(e.ModelFamily) {
		return e.ModelFamily + "/eval-model"
	}
	return "openrouter/eval-model"
}

func summarizeProposal(changes []FilePatch, simIDs []string) string {
	files := make([]string, 0, len(changes))
	for _, c := range changes {
		files = append(files, c.RelPath)
	}
	return fmt.Sprintf("Update %s to address %d SIM cluster(s)", strings.Join(files, ", "), len(simIDs))
}

func proposalID(targetDir string, simIDs []string, changes []FilePatch, nonce int64) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|%s", nonce, targetDir, strings.Join(simIDs, ","))
	for _, c := range changes {
		_, _ = h.Write([]byte("|" + c.RelPath + "|" + c.AfterContent))
	}
	sum := h.Sum(nil)
	return "prop_" + hex.EncodeToString(sum[:6])
}

func truncateText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}
