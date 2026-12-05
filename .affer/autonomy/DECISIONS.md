# AFFER Autonomy — Decisions

## D1 — Slash commands are declarative specs over optional interfaces
Commands in `internal/tui/commands.go` assert small interfaces on the
Controller; headless and test fakes opt in by implementing them. Kept for new
feature commands (effort/copy/goal/loop/btw/recap/feedback).
Rationale: zero coupling to App internals; fakes stay small.
Trade-off: interface-per-feature can proliferate; acceptable at current size.

## D2 — /goal implemented as context-note injection, not a system prompt
`Agent.NoteContext` queues a bracketed reminder consumed once per user turn.
Chosen over mutating system prompt: survives compaction better, no transcript
pollution, pause/resume is trivial.

## D3 — /loop fires through the normal submit path
Loop prompts go through `startRun` → same queue/interrupt semantics as user
input; skipped while busy. Chosen over a separate executor: inherits all
safety (permissions, cancel, checkpointing) for free.

## D4 — /btw runs a one-shot provider call outside the session
No transcript writes, no store writes; bounded 120s timeout, ≤2048 max tokens.
Matches Claude Code /btw semantics.
