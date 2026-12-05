# AFFER Autonomy — Evaluations

## Baseline
- Suite: `go test ./...` — all green as of commit 9a60201 (see STATE.md).
- No comparative harness benchmarks run yet. No claims of superiority.

## Planned eval tasks (to implement)
1. Bug-fix task on a fixture repo: does the agent localize + fix + run tests?
2. Multi-file refactor task.
3. Context-heavy task: repo > model window → does compaction preserve goal?
4. Error-recovery task: inject failing tool call → does agent correct args?
5. Long-running task: /loop-style recurrence → state consistency.

## Metrics to record per run
model+version, harness config, wall time, in/out/cache tokens, tool failures,
test pass/fail, regressions, human interventions.
