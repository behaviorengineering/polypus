---
name: polypus-batch
description: >-
  Polypus batch lifecycle through Bifrost batch APIs and an OpenAI facade: live
  retrieve counts, provider status on spans, last-known JSON on poll miss. Use when
  editing batch submitters, GET /v1/batches/{id}, bifrost/core pin, or
  internal/clients/*/batch.go.
---

# Polypus batch

**Moral:** Batch is Bifrost's batch surface plus Polypus's OpenAI-shaped store and HTTP. Do not maintain a second provider batch client in parity with `github.com/maximhq/bifrost/core`.

## When to load

- `internal/gateway/batches`, `internal/gateway/batch.go`, or batch submitter wiring in `internal/gateway/server.go`
- Bumping `github.com/maximhq/bifrost/core` for batch providers
- Adding batch support for a backend already in the router
- Tempted to extend `internal/clients/openrouter/batch.go` or similar owned HTTP batch clients

## Pin probe (recorded)

As of the `feat/batch-live-status` work, published `github.com/maximhq/bifrost/core` through **v1.17.1** still returns `NewUnsupportedOperationError` from OpenRouter `BatchRetrieve`. Polypus keeps the thin owned OpenRouter client on the submitter path until a newer **published** `v*` tag implements it. Load skill `manage-go-releases` when bumping the pin.

## CONSTRAINT: Bifrost batch APIs first

MUST call Bifrost `BatchCreate`, `BatchRetrieve`, `BatchResults`, and `Cancel` when the pinned `github.com/maximhq/bifrost/core` implements that operation for the backend's provider.

MUST pin a published `v*` (`go get github.com/maximhq/bifrost/core@vX.Y.Z`, then `go mod tidy`) when a newer tag implements batch for a provider Polypus already serves.

MUST NOT fork, patch the module cache, or open an upstream pull request on Bifrost.

- Enforcement: `go doc` or module cache source for `BatchRetrieve` on the provider package before routing OpenRouter through Bifrost.
- Violation: STOP, revert a stub `BatchRetrieve` call, keep or shrink the thin owned client.

CORRECT:

```text
Anthropic retrieve via bf.BatchRetrieveRequest in internal/gateway/router/batch.go
OpenRouter via the same after go list -m shows a tag where BatchRetrieve is implemented
```

PROHIBITED:

```text
Copy OpenRouter's Batch API into internal/clients/openrouter feature-for-feature while Bifrost stubs BatchRetrieve, then maintain both.
```

## CONSTRAINT: Leaf internal/batch

MUST keep `internal/batch` a leaf: OpenAI store and `Public()` only. Mapping from Bifrost retrieve fields lives in `internal/gateway/batches`.

MUST copy live `request_counts` on retrieve when `completed + failed <= total` and `total > 0`.

MUST keep the create-time `request_counts.total` when the provider sends incomplete or zero totals.

MUST keep the provider status word on the refresh span (`polypus.batch.provider_status`) and on persisted `Meta.ProviderStatus` (omitted from `Public()`).

MUST return last-known OpenAI JSON on a refresh miss (HTTP 200), not 5xx.

NEVER add or extend `internal/clients/*/batch.go` to duplicate a Bifrost batch API. If Bifrost stubs it and the provider has a batch API, bump Bifrost or wait. A thin owned client is only for providers Bifrost does not model (Cloudflare Workers AI `queueRequest` today; OpenRouter only while the latest published tag still stubs `BatchRetrieve`).

NEVER invent a fourth public status enum. Bifrost `schemas.BatchStatus` in, OpenAI `batch.Status` out (`finalizing` is allowed).

- Enforcement: `TestBatchesStaysInsideTheGateway` and no `github.com/maximhq/bifrost` import under `internal/batch`.
- Violation: STOP, move mapping to `internal/gateway/batches`, drop bifrost import from the leaf.

## Operator probes

```bash
curl -sS "http://127.0.0.1:1320/v1/batches/batch_xxx" | jq '{status,request_counts}'
POLYPUS_SMOKE_BATCH=1 go tool task smoke-batch
```