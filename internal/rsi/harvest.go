package rsi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/affer-dev/affer/internal/harness"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
)

var (
	reWinPath  = regexp.MustCompile(`[A-Za-z]:\\[^\s"'` + "`" + `:]+`)
	reUnixPath = regexp.MustCompile(`/(?:Users|home|tmp|var|etc|opt|mnt|c)/[^\s"'` + "`" + `:]+`)
	reUUID     = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`)
	reDuration = regexp.MustCompile(`\b(?:\d+(?:\.\d+)?(?:ms|us|µs|ns|h|m|s))+\b`)
	reDigits   = regexp.MustCompile(`\b\d+\b`)
	reSpace    = regexp.MustCompile(`\s+`)
)

// HarvestStore scans SQLite sessions read-only, extracts friction/failure Signals,
// updates the SIM ledger idempotently, and persists it if modified.
func HarvestStore(st *store.Store, ledger *Ledger, opts HarvestOptions) (*HarvestReport, error) {
	if st == nil {
		return nil, fmt.Errorf("rsi: store is required")
	}
	if ledger == nil {
		return nil, fmt.Errorf("rsi: ledger is required")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}

	sessions, err := st.ListSessionsWithFilter(store.ListSessionsFilter{
		ProjectDir:      opts.ProjectDir,
		AllProjects:     opts.AllProjects,
		IncludeArchived: opts.IncludeArchived,
		Limit:           limit,
		SortBy:          "updated",
	})
	if err != nil {
		return nil, err
	}

	report := &HarvestReport{
		LedgerPath:  ledger.Path(),
		ClassCounts: make(map[FailureClass]int),
	}
	var allSignals []Signal
	for _, sess := range sessions {
		if opts.SinceMs > 0 && sess.TimeUpdated < opts.SinceMs {
			continue
		}
		msgs, err := st.History(sess.ID, true)
		if err != nil {
			continue
		}
		report.SessionsScanned++
		if len(msgs) == 0 {
			continue
		}
		sigs := AnalyzeSession(sess, msgs)
		if len(sigs) > 0 {
			report.SessionsWithSignals++
			for _, sig := range sigs {
				report.ClassCounts[sig.Class]++
			}
			allSignals = append(allSignals, sigs...)
		}
	}

	report.SignalsFound = len(allSignals)
	created, updated := ledger.Upsert(allSignals)
	report.EntriesCreated = created
	report.EntriesUpdated = updated
	if created > 0 || updated > 0 {
		if err := ledger.Save(); err != nil {
			return nil, err
		}
	}
	report.TotalLedgerEntries = ledger.Count()
	report.TopEntries = ledger.Entries(FilterOptions{Limit: 10})
	return report, nil
}

// AnalyzeSession inspects a single session's ordered message history and emits
// deterministic Signals for harness failures, denials, loops, and errors.
func AnalyzeSession(sess *schema.Session, msgs []schema.Message) []Signal {
	if sess == nil || len(msgs) == 0 {
		return nil
	}
	family := harness.ModelFamily(sess.Model)
	lastUserPrompt := ""

	var signals []Signal
	var lastCallSig string
	sameCallStreak := 0
	var lastErrTool string
	errToolStreak := 0
	resolvedCalls := make(map[string]bool)
	callToolByID := make(map[string]string)
	invalidArgsCallIDs := make(map[string]bool)
	var toolCalls []struct {
		callID, msgID string
		tool          string
		ts            int64
	}

	for _, m := range msgs {
		switch m.Role {
		case schema.RoleUser:
			for pi, p := range m.Parts {
				switch p.Type {
				case schema.PartText:
					if strings.HasPrefix(p.Text, "[Stop Hook Feedback]:") {
						sigText := normalizeSignature(p.Text)
						signals = append(signals, buildSignal(sess, family, FailureHookBlock, "", m.ID, partEvidenceKey(m.ID, p.ID, pi),
							sigText,
							"Stop hook blocked completion",
							formatExcerpt(lastUserPrompt, p.Text),
							m.TimeCreated))
					} else if t := strings.TrimSpace(p.Text); t != "" {
						lastUserPrompt = t
						lastCallSig = ""
						sameCallStreak = 0
						lastErrTool = ""
						errToolStreak = 0
					}
				case schema.PartToolResult:
					if p.CallID != "" {
						resolvedCalls[p.CallID] = true
					}
					toolName := nonEmpty(p.Tool, callToolByID[p.CallID])
					if !p.IsError {
						if toolName == lastErrTool {
							lastErrTool = ""
							errToolStreak = 0
						}
						continue
					}
					if p.CallID != "" && invalidArgsCallIDs[p.CallID] {
						// Already recorded via PartToolCall.InvalidArgs for this call.
						continue
					}
					cls, sum := classifyToolResultError(p.Output)
					sigText := normalizeSignature(p.Output)
					if cls == FailureInvalidToolArgs && toolName != "" {
						sigText = "invalid_json_args:" + strings.ToLower(toolName)
					}
					label := nonEmpty(toolName, "tool")
					signals = append(signals, buildSignal(sess, family, cls, toolName, m.ID, partEvidenceKey(m.ID, p.ID, pi),
						sigText, sum, formatExcerpt(lastUserPrompt, label+": "+p.Output), m.TimeCreated))

					if cls == FailureToolError && toolName != "" {
						if toolName == lastErrTool {
							errToolStreak++
						} else {
							lastErrTool = toolName
							errToolStreak = 1
						}
						if errToolStreak == 3 {
							signals = append(signals, buildSignal(sess, family, FailureToolLoop, toolName, m.ID,
								partEvidenceKey(m.ID, p.ID, pi)+"|errloop",
								"consecutive_tool_errors:"+strings.ToLower(toolName),
								fmt.Sprintf("%s failed 3+ consecutive times", toolName),
								formatExcerpt(lastUserPrompt, label+": "+p.Output), m.TimeCreated))
						}
					}
				}
			}

		case schema.RoleAssistant:
			for pi, p := range m.Parts {
				switch p.Type {
				case schema.PartToolCall:
					if p.CallID != "" {
						if p.Tool != "" {
							callToolByID[p.CallID] = p.Tool
						}
						toolCalls = append(toolCalls, struct {
							callID, msgID string
							tool          string
							ts            int64
						}{p.CallID, m.ID, p.Tool, m.TimeCreated})
					}
					if strings.TrimSpace(p.InvalidArgs) != "" {
						if p.CallID != "" {
							invalidArgsCallIDs[p.CallID] = true
						}
						signals = append(signals, buildSignal(sess, family, FailureInvalidToolArgs, p.Tool, m.ID,
							partEvidenceKey(m.ID, p.ID, pi),
							"invalid_json_args:"+strings.ToLower(p.Tool),
							fmt.Sprintf("model emitted invalid JSON arguments for %s", p.Tool),
							formatExcerpt(lastUserPrompt, p.Tool+" raw="+p.InvalidArgs), m.TimeCreated))
					}
					callSig := canonicalToolCall(p.Tool, p.Args)
					if callSig != "" && callSig == lastCallSig {
						sameCallStreak++
					} else {
						lastCallSig = callSig
						sameCallStreak = 1
					}
					if sameCallStreak == 3 {
						signals = append(signals, buildSignal(sess, family, FailureToolLoop, p.Tool, m.ID,
							partEvidenceKey(m.ID, p.ID, pi)+"|repeat",
							"repeated_identical_call:"+strings.ToLower(p.Tool),
							fmt.Sprintf("model repeated identical %s call 3+ times", p.Tool),
							formatExcerpt(lastUserPrompt, callSig), m.TimeCreated))
					}
				case schema.PartFinish:
					switch p.Reason {
					case schema.FinishError, schema.FinishMaxTokens, schema.FinishCanceled:
						signals = append(signals, buildSignal(sess, family, FailureFinishError, "", m.ID,
							partEvidenceKey(m.ID, p.ID, pi),
							"finish:"+string(p.Reason),
							fmt.Sprintf("assistant turn ended with finish reason %s", p.Reason),
							formatExcerpt(lastUserPrompt, "finish="+string(p.Reason)), pickTS(p.Time, m.TimeCreated)))
					}
				}
			}
		}
	}

	for idx, tc := range toolCalls {
		if !resolvedCalls[tc.callID] {
			signals = append(signals, buildSignal(sess, family, FailureFinishError, tc.tool, tc.msgID,
				fmt.Sprintf("%s|%s|orphan|%d", tc.msgID, tc.callID, idx),
				"unclosed_tool_call:"+strings.ToLower(tc.tool),
				fmt.Sprintf("tool call %s had no recorded tool_result", tc.tool),
				formatExcerpt(lastUserPrompt, "orphan tool_call: "+tc.tool), tc.ts))
		}
	}
	return signals
}

func buildSignal(sess *schema.Session, family string, cls FailureClass, tool, msgID, partKey, signature, summary, excerpt string, ts int64) Signal {
	if ts == 0 {
		ts = sess.TimeUpdated
	}
	if signature == "" {
		signature = string(cls)
	}
	layer, hyp := suggestRemediation(cls, tool, signature)
	evHash := sha256.Sum256([]byte(sess.ID + "|" + partKey + "|" + string(cls)))
	return Signal{
		EvidenceID:     hex.EncodeToString(evHash[:8]),
		SessionID:      sess.ID,
		ProjectDir:     sess.ProjectDir,
		Model:          sess.Model,
		ModelFamily:    family,
		HarnessVersion: sess.HarnessVersion,
		PermissionMode: sess.PermissionMode,
		Class:          cls,
		Tool:           strings.ToLower(strings.TrimSpace(tool)),
		MessageID:      msgID,
		Signature:      signature,
		Summary:        summary,
		TraceExcerpt:   excerpt,
		TargetLayer:    layer,
		Hypothesis:     hyp,
		Timestamp:      ts,
	}
}

func classifyToolResultError(output string) (FailureClass, string) {
	trimmed := strings.TrimSpace(output)
	switch {
	case strings.HasPrefix(trimmed, "[PreToolUse Hook Blocked]"):
		return FailureHookBlock, "PreToolUse hook blocked tool execution"
	case strings.HasPrefix(trimmed, "[permission denied]"):
		if strings.Contains(trimmed, "plan mode") || strings.Contains(trimmed, "another call in this round was denied") {
			return FailurePlanModeDenial, "Plan mode or parallel round blocked tool execution"
		}
		return FailurePermissionDenial, "Permission check denied tool execution"
	case strings.HasPrefix(trimmed, "Error: permission denied"):
		return FailurePermissionDenial, "Permission check denied tool execution"
	case strings.Contains(trimmed, "invalid JSON arguments"):
		return FailureInvalidToolArgs, "Model emitted invalid JSON tool arguments"
	default:
		return FailureToolError, "Tool call returned an execution error"
	}
}

func suggestRemediation(cls FailureClass, tool, sig string) (layer, hypothesis string) {
	switch cls {
	case FailurePlanModeDenial:
		return "permissions", "Filter non-read-only tools from tool schema in plan mode and clarify read-only prompt directive"
	case FailurePermissionDenial:
		return "permissions", "Pre-check session/project allow rules or tighten prompt guidance before calling restricted tools"
	case FailureInvalidToolArgs:
		return "tool_schema", "Simplify or clarify parameter schema and add schema example for " + nonEmpty(tool, "tool")
	case FailureToolLoop:
		return "harness_loop", "Inject loop-breaker hint or fail-fast diagnostic when identical tool calls/errors repeat"
	case FailureHookBlock:
		return "hooks", "Surface PreToolUse/Stop hook constraint in Tier-1 system prompt so model avoids blocked actions"
	case FailureFinishError:
		if strings.Contains(sig, "max_tokens") {
			return "prompt", "Tighten response conciseness or trigger earlier context compaction before output truncation"
		}
		return "harness_loop", "Inspect provider error/interrupt resilience and trailing tool-call repair around failures"
	default:
		return "prompt", "Clarify tool usage preconditions or add pre-check guidance for " + nonEmpty(tool, "tool")
	}
}

func normalizeSignature(raw string) string {
	s := strings.TrimSpace(raw)
	if lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n"); len(lines) > 1 {
		last := strings.TrimSpace(lines[len(lines)-1])
		if strings.HasPrefix(last, "[timed out after ") {
			s = last
		} else {
			s = lines[0]
		}
	}
	s = reWinPath.ReplaceAllString(s, "<path>")
	s = reUnixPath.ReplaceAllString(s, "<path>")
	s = reUUID.ReplaceAllString(s, "<uuid>")
	s = reDuration.ReplaceAllString(s, "<dur>")
	s = reDigits.ReplaceAllString(s, "<n>")
	s = reSpace.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)
	if len(s) > 140 {
		s = s[:140]
	}
	return s
}

func canonicalToolCall(tool string, args any) string {
	t := strings.ToLower(strings.TrimSpace(tool))
	if t == "" {
		return ""
	}
	b, err := json.Marshal(args)
	if err != nil {
		return t
	}
	raw := t + "(" + string(b) + ")"
	if len(raw) > 200 {
		raw = raw[:200]
	}
	return raw
}

func formatExcerpt(prompt, failure string) string {
	p := strings.TrimSpace(reSpace.ReplaceAllString(prompt, " "))
	f := strings.TrimSpace(reSpace.ReplaceAllString(failure, " "))
	if len(p) > 200 {
		p = p[:200] + "..."
	}
	if len(f) > 350 {
		f = f[:350] + "..."
	}
	if p == "" {
		return f
	}
	return "user: " + p + " | fail: " + f
}

func partEvidenceKey(msgID, partID string, idx int) string {
	if partID != "" {
		return msgID + "|" + partID
	}
	return fmt.Sprintf("%s#%d", msgID, idx)
}

func pickTS(a, b int64) int64 {
	if a > 0 {
		return a
	}
	return b
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
