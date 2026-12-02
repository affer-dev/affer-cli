# Model pricing and cost estimates

The built-in catalog records provider-published standard token rates checked
on December 1, 2026. Updating this catalog changes affer's local cost estimate.
The provider determines the actual bill.

## Catalog and units

`internal/ai/catalog.go` defines preset model IDs, default models, prices,
context windows, output defaults, and reasoning and attachment capabilities.
`Input`, `Output`, `CacheIn` (cache writes), and `CacheOut` (cache reads) are
USD per million tokens.

`EffectiveCatalog` combines built-ins with cached discovery through
`MergeCatalog`. Sparse model-list responses preserve verified prices and
capabilities. Legacy cache entries for known models use the current built-in
metadata. OpenRouter discovery can supply published live token rates.

`PricingUnknown` distinguishes missing rates from verified zero-cost models.
Unknown-priced usage keeps its token counts and contributes zero to the
known-dollar subtotal. Usage and session records retain the uncertainty flag,
and the CLI and TUI identify the incomplete cost estimate.

## Calculation and coverage

`internal/schema/schema.go` calculates the covered text-token subtotal.

```
cost = (input*Input + output*Output + cacheW*CacheIn + cacheR*CacheOut) / 1e6
```

Missing cache rates retain the legacy `Input*1.25` write and `Input*0.10`
read fallbacks. Current built-in entries supply explicit published cache
rates where available.

The scalar rates cover the standard base or short-prompt paid tier. They do
not calculate prompt-length premiums, batch or fast-mode prices, regional
charges, or separate tool, storage, audio, and image fees. Published temporary
Gemini Flash rates switch on their documented expiration date. These limits
apply even when all text-token rates are known.

## Sources and verification

- [OpenAI model specifications](https://developers.openai.com/api/docs/models)
- [Claude model specifications and pricing](https://platform.claude.com/docs/en/models/overview)
- [Gemini API pricing](https://ai.google.dev/gemini-api/docs/pricing)
- [OpenRouter model discovery](https://openrouter.ai/api/v1/models)

Run `go build ./...`, `go test ./...`, and `go vet ./...` after changing
catalog or accounting logic. Catalog tests cover current defaults, partial
discovery, cache upgrades, and unknown pricing. Schema and store tests cover
cost math and persistent usage totals.
