# Model Pricing — Rationale for Cuts

## Summary

This document explains why we are reducing the per-token prices defined in
`internal/ai/catalog.go` (`BuiltinCatalog`) and how the change affects cost
accounting.

## Where prices are defined

All preset model prices live in one place:

- `internal/ai/catalog.go` → `BuiltinCatalog(provider string)` returns a
  `map[string]schema.ModelPrice` per provider (anthropic, openai, gemini,
  groq, deepseek, openrouter, ollama).
- Prices are **USD per 1M tokens** (`Input`, `Output`, optional `CacheIn`,
  `CacheOut`), plus metadata (`ContextWindow`, `DefaultMaxTokens`,
  `CanReason`, `SupportsAttachments`).

Cost is computed in `internal/schema/schema.go` → `Usage.ComputeCost`:

```
cost = (input*Input + output*Output + cacheW*CacheIn + cacheR*CacheOut) / 1e6
```

Cache rates fall back to `Input*1.25` (write) and `Input*0.10` (read) when
`CacheIn`/`CacheOut` are zero.

## Why we are cutting prices

1. **Competitive positioning.** Several preset prices are above the current
   market rate for equivalent models. Aligning them keeps affer attractive
   versus competing coding agents.
2. **Cheaper defaults drive adoption.** New users pick the default model per
   provider (`DefaultModelForProvider`). Lowering the default model's price
   reduces first-run sticker shock and improves conversion.
3. **Cache economics.** Cache reads/writes are a large share of real spend in
   long agent sessions. Explicit, lower `CacheIn`/`CacheOut` values reward
   prompt caching and cut session cost more than headline input/output cuts.
4. **Premium tier sanity.** Opus / Sonnet / GPT-4o class models dominate cost
   per session. Trimming these has the highest absolute impact while budget
   models (flash-lite, groq, deepseek-chat) stay untouched to preserve a free
   / cheap tier.
5. **Single source of truth.** Keeping every price in `BuiltinCatalog` means a
   price change is one localized edit, not a scattered search-and-replace.

## Scope of the change

- Edit only the `Input` / `Output` (and optionally `CacheIn` / `CacheOut`)
  fields inside `BuiltinCatalog` in `internal/ai/catalog.go`.
- Do **not** change `ComputeCost` or the `ModelPrice` struct — the formula and
  fallbacks stay as-is so existing sessions and tests remain valid.
- Metadata fields (`ContextWindow`, `DefaultMaxTokens`, `CanReason`,
  `SupportsAttachments`) are unchanged.

## Verification

After editing prices:

```bash
go build ./...
go test ./...
```

`internal/schema/schema_test.go` covers the cost math and cache fallbacks;
`internal/ai/ai_test.go` covers catalog behavior. All must stay green.