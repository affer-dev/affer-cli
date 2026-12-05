# AFFER Autonomy — Backlog

Priorities: P0 security/data-loss · P1 harness reliability · P2 major missing
capability/perf · P3 UX/workflow · P4 cosmetic.

## Identified / candidate items

| # | Item | Pri | Status | Notes |
|---|------|-----|--------|-------|
| 1 | Audit agent-loop retry/error classification (does a failed tool call get corrected args or blind retry?) | P1 | open | inspect internal/agent loop + tools error surfacing |
| 2 | Tool-result size truncation / context budget enforcement | P1 | open | check whether huge tool outputs are capped before hitting model context |
| 3 | Eval harness: repeatable task suite + metrics (success rate, tokens, tool failures) | P2 | open | EVALUATIONS.md scaffold exists; needs task fixtures + runner |
| 4 | Semantic/code search tool quality (rg-based vs symbol-aware) | P2 | open | inspect internal/tools search impl vs repo size |
| 5 | Compaction fidelity: does summary preserve decisions/todos/file state? | P2 | open | internal/compact |
| 6 | Concurrent tool-call execution where safe (parallel reads) | P3 | open | check if tool calls run sequentially always |
| 7c2 | Headless `affer run "/cmd"` sends slash text to the model (no dispatch; only `tui` piped path dispatches) | P2 | open | run.go has no Controller; either reject builtin-slash input or wire dispatch |
| 7 | ~~Headless /loop support~~ → partially resolved: piped `affer tui` now dispatches commands; /loop still TUI-tick only | P3 | open | loopTick lives in Bubble Tea model; headless won't fire recurring prompts |
| 7b | ~~PipedMode dead code~~ → FIXED bd15cb5 | — | done | `affer tui` with piped stdin now runs runPiped |
| 8 | Persistent project memory across sessions (beyond session store) | P2 | open | RSI exists; check cross-session recall |
| 9 | Streaming latency / first-token UX polish | P4 | open | |
| 10 | Capability matrix refresh vs Codex/Claude/Grok quarterly | P3 | open | analysis/ docs exist |

## Completed
- Competitor UX ports: /effort /copy /goal /loop /btw /recap /feedback /rename (9a60201)
