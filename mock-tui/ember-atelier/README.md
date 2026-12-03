# ember-atelier

A self-contained terminal UI design mock for affer. It is a refined warm evolution of the current charcoal/terracotta identity: premium, calm, editorial, and highly readable without replacing the production TUI.

## Concept

`ember-atelier` treats the terminal like a carefully set print page rendered in the constraints of a shell:

- **Calm charcoal canvas** — warm umber neutrals replace stark black/gray contrast while preserving the transparent-surface feel of the production UI.
- **Ember as a verb** — coral is reserved for action: focused composer borders, active selections, key commands, and live state. It is never used as generalized decoration.
- **Editorial measure** — transcript copy is composed in a narrower reading column with generous air, while metadata and tool rows stay compact.
- **Quiet hierarchy** — ivory primary text, parchment secondary text, muted umber borders, and small apricot eyebrow labels create hierarchy without visual noise.
- **Warm but functional state color** — sage success, slate tool rows, muted rose errors, and amber warnings support scanning while staying inside the warm palette.

## Architecture preserved

The mock keeps the same overall application anatomy visible in the current affer TUI:

1. a spacious workspace/welcome or transcript region,
2. rounded cards and overlay panels,
3. a centered connect-integration modal surface,
4. a bottom-anchored slash-command surface,
5. a persistent composer with status metadata above it,
6. footer keyboard hints and permission-mode state.

All implementation is local to this directory. `internal/tui` is not imported, modified, or replaced.

## Scenes

- `welcome` — launch card with the sunrise mark, model/cwd metadata, and getting-started tips.
- `transcript` — user bar, thinking affordance, tool rows, assistant response, and compact visual-language diff.
- `connect` — dimmed workspace with a centered integration picker.
- `commands` — transcript context with a bottom command palette above the composer.

## Run

Interactive mock:

```sh
go run ./mock-tui/ember-atelier
```

Start on a particular scene:

```sh
go run ./mock-tui/ember-atelier --scene connect
```

Keys: `tab`/`shift+tab` or arrows cycle scenes, `1`-`4` jump directly, `up`/`down` move mock selections, `esc` returns to welcome, `q` quits.

Deterministic snapshot output:

```sh
NO_COLOR=1 go run ./mock-tui/ember-atelier --snapshot --scene welcome --width 110 --height 34 --no-color
```

When piping a colored frame into another renderer, add `--force-color` to preserve true-color ANSI sequences.

Verification:

```sh
go test ./mock-tui/ember-atelier
go build ./mock-tui/ember-atelier
```

## Design tokens

| Role | Token | Intent |
| --- | --- | --- |
| action accent | `#DE6B4A` | warm ember coral for selection/focus/primary hints |
| editorial accent | `#EFA35F` | apricot eyebrow labels and cursor warmth |
| highlight | `#E6B86F` | sunrise crown and restrained emphasis |
| primary text | `#EDE5DA` | warm ivory, softer than pure white |
| strong text | `#FFF7EA` | headings and user prompts |
| secondary text | `#B9AA9A` | parchment metadata |
| dim text | `#7F7368` | hints, shortcuts, inactive chrome |
| border | `#46382F` | visible but quiet umber outline |
| user bar | `#28211C` | low-contrast warm prompt strip |
| success | `#A7BE82` | sage rather than neon green |
| tool | `#A4AEBA` | cool slate counterpoint for command/tool names |
| error | `#D87268` | muted rose, assertive without alarm |

## Files

- `main.go` — launchable Bubble Tea mock and snapshot CLI.
- `theme.go` — palette and semantic design tokens.
- `render.go` — width-safe composition helpers, workspace/composer chrome, scene plumbing.
- `scenes.go` — welcome, transcript, connect, and command-palette compositions.
- `render_test.go` — lightweight width, height, content, and token invariants.
- `snapshot-welcome.txt` — representative no-color rendered frame.
- `snapshot-welcome.png` — representative color rendering of the launch scene.
