# Contributing

Thanks for improving affer.

## Development setup

- Go 1.27.4 or newer
- Node.js 18 or newer for npm packaging checks

```bash
go test ./...
go vet ./...
npm pack --dry-run
```

Before opening a pull request:

1. Format changed Go files with `gofmt`.
2. Run `go vet ./...` and `go test -count=1 ./...`.
3. If available, run `staticcheck ./...` and keep the tree clean.
4. Test cross-platform behavior when touching paths, process management, shell execution, encodings, or terminal rendering.
5. Add regression tests for correctness and security fixes.

## Security changes

Do not open public issues or pull requests that disclose an unpatched vulnerability. Use the private reporting process in [SECURITY.md](SECURITY.md) first.

## Commit and PR expectations

- Keep changes focused and explain user-visible behavior in the PR body.
- Do not commit API keys, tokens, local config files, or generated `dist/` artifacts.
- Preserve zero-CGO static binary support unless a dependency change is explicitly discussed.
- Update docs when command, configuration, permission, trust, or security semantics change.
