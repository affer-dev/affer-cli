# neon-operations mock TUI

`neon-operations` is a self-contained visual concept for affer's terminal interface. It reuses the same product architecture as the production TUI — a spacious workspace with a welcome/transcript area, rounded cards, command and connection surfaces, a bottom composer, and persistent keyboard/status hints — but interprets it as a cybernetic operations console.

This is a mock only. It does not read affer configuration, call providers, edit files, or replace anything under `internal/tui`.

## Run

```sh
go run ./mock-tui/neon-operations
```

Controls in the interactive mock:

- `tab` / `shift+tab`: cycle console → commands → connect
- `1`: console workspace
- `2`: slash-command surface
- `3`: connect-integration surface
- `esc`: return to the console surface
- `q` or `ctrl+c`: quit

Render deterministic frames without entering the alternate screen:

```sh
go run ./mock-tui/neon-operations --snapshot --surface console
go run ./mock-tui/neon-operations --snapshot --surface commands --width 100 --height 32
go run ./mock-tui/neon-operations --snapshot --surface connect --width 100 --height 32
NO_COLOR=1 go run ./mock-tui/neon-operations --snapshot --surface console
```

## Design concept

The production affer interface is calm, spacious, and terminal-native. `neon-operations` keeps those structural rules while shifting the visual language toward a live mission-control surface:

- **Cyan is the operational primary.** It marks focus, active borders, command names, live provider state, and the composer prompt.
- **Violet is the system/information layer.** It frames overlays, labels briefing metadata, and separates machine state from user actions.
- **Magenta is reserved for high-value signals.** Section headers, release state, and selected metadata use it sparingly so the interface does not become noise.
- **Telemetry is metadata, not decoration.** Token/cost/latency information lives in the status row; command and provider rows carry compact operational badges; tool rows use right-aligned outcome data.
- **Rounded cards remain the core container language.** The welcome card, slash-command popup, integration picker, and composer all preserve affer's rounded-panel architecture.
- **The workspace stays terminal-native.** Panels inherit the terminal background rather than using a heavy full-screen canvas, keeping the concept credible as a real CLI rather than a game-like dashboard.
- **The logo is a reinterpretation, not a copy.** affer's sunrise geometry becomes an angular signal uplink over a hard telemetry horizon, using the three accent colors as a vertical energy ramp.

## Files

- `main.go` — launchable Bubble Tea mock, keyboard surface switching, deterministic snapshot mode
- `theme.go` — color tokens and semantic Lip Gloss styles
- `render.go` — layout, banner, transcript, command popup, connect overlay, composer, and frame composition
- `data.go` — static mock commands, providers, model, and workspace metadata
- `render_test.go` — width, height, content, determinism, responsive-layout, and token-invariant tests

## Verification

```sh
go test ./mock-tui/neon-operations
go build ./mock-tui/neon-operations
```
