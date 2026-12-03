# paper-focus mock TUI

`paper-focus` is a self-contained terminal UI design mock for affer. It keeps the production TUI's recognizable architecture — spacious workspace, rounded cards, bottom-docked composer, context/model status row, footer hints, command palette, and connect integration surface — while exploring a quieter editorial visual direction.

This is a mock, not a replacement for `internal/tui`: it has no agent runtime, provider authentication, session persistence, or real command execution.

## Concept

The design treats the terminal like a page in a premium documentation tool:

- **Paper and ink:** elevated surfaces use warm paper (`#F3EEE2`) with dark ink typography instead of the production dark card treatment.
- **One confident accent:** moss green (`#476D54`) is reserved for action state, selection, focus rules, and the active model indicator.
- **Low visual noise:** hairline rules replace heavy chrome; most metadata is muted; the workspace outside cards inherits the terminal background.
- **Editorial measure:** transcript content is centered in a narrower reading column rather than spreading edge-to-edge.
- **Typographic brand mark:** the sunrise illustration is reinterpreted as a drop-cap `A`, hairline rule, and small-caps `PAPER / FOCUS` label.
- **Generous whitespace:** the empty state is vertically centered and the command/connect cards use blank rows as deliberate rhythm.

## Run

From the repository root:

```bash
go run ./mock-tui/paper-focus
```

Keys in the interactive mock:

| Key | Action |
|---|---|
| `tab` | switch between welcome and transcript scenes |
| `c` | toggle the connect integration card |
| `/` | toggle the command palette and seeded `/` composer input |
| `esc` | close a surface or return to the welcome scene |
| `q` / `Ctrl+C` | quit |

## Deterministic snapshots

The mock can render one static frame without entering Bubble Tea's alternate screen:

```bash
go run ./mock-tui/paper-focus --snapshot welcome --width 100 --height 32
go run ./mock-tui/paper-focus --snapshot transcript --width 100 --height 32
go run ./mock-tui/paper-focus --snapshot connect --width 100 --height 32
go run ./mock-tui/paper-focus --snapshot commands --width 100 --height 32
```

Use `--no-color` or `NO_COLOR=1` for plain text output.

## Verification

```bash
go test ./mock-tui/paper-focus
go build ./mock-tui/paper-focus
```

The tests check exact canvas height, per-line width invariants across welcome/transcript/command/connect scenes, and the presence of the architectural elements the mock is intended to preserve.

## Files

- `main.go` — launchable Bubble Tea shell, keyboard scene switching, and deterministic snapshot CLI.
- `theme.go` — paper/ink/moss design tokens plus semantic span tones and span rendering helpers.
- `render.go` — pure renderers for the welcome workspace, transcript, composer, command palette, connect card, and modal compositing.
- `main_test.go` — lightweight width, height, and content invariants.
