---
name: polypus-operator
description: >-
  Operates Polypus inference gateway: health, config, allow-list, smoke tests,
  model harness, thinking policy, Phoenix traces, HyperDX ClickHouse recreate.
  Use when Polypus is down, models are rejected, chat returns empty content,
  downstream inference jobs fail, HyperDX is empty while Phoenix has traces, or
  smoke-collector names missing __hdx_materialized_* columns. Not for case
  intake or timeline.
---

# Polypus operator

**Moral:** Diagnose with probes, then fix config or supervision. HTTP clients call only `:1320`.

## Start every task

1. Confirm workspace: Polypus repo root (or this tree nested under `providers/polypus/` in a parent monorepo).
2. For Compose deploy: use `polypus deploy` (`run`, `smoke`, `smoke-collector`, `verify-images`, `export-env`; start with `polypus deploy init`, set `tailnet:` in `~/.config/polypus/deploy/config.yaml`, then `polypus deploy run --dry-run`; `--config` or `POLYPUS_DEPLOY_CONFIG` picks another environment; each environment is its own compose project, Tailscale host and keyring service, all `polypus-<identifier>`, so its secrets go under that keyring service: `polypus deploy secret set <ENV>`; after the first deploy, `polypus deploy client-key` locks the gateway with a key the smoke then sends). The homelab still deploys from **gitlab.com/xynova/polypus-local** until it switches over; wire **operatorconfig** via `go list -m -f '{{.Dir}}' github.com/behaviorengineering/operatorconfig` and that module's `ai-copilots/BOOTSTRAP.md` (do not copy operatorconfig skill bodies here).
3. Load shard when needed: [config-reference.md](config-reference.md), [troubleshooting.md](troubleshooting.md), [harness.md](harness.md), [thinking-policy.md](thinking-policy.md), [openai-compat.md](openai-compat.md), [windows-gitlab-deploy.md](windows-gitlab-deploy.md) (pointer to polypus-local + keyring).
4. Run health before deep edits: `curl -sf http://127.0.0.1:1320/health | jq .` (upstream probe: `/health/backends`, which needs the gateway access key once a key exists)

## Supervision (MUST)

| Action | Command |
|--------|---------|
| Start | `go tool task serve` |
| Stop | `go tool task serve-down` |
| Detached | `./scripts/pc-up.sh -D` (unix-socket API; `serve-down` uses that socket. TUI keeps `--no-server`) |

**MUST NOT** start `bin/polypus` or MLX in ad-hoc Cursor shells.

MLX is opt-in: `go tool task serve` starts it only when the config sets `processes.mlx: true` (the example config does) or `POLYPUS_ENABLE_MLX=1`, and it needs `go tool task mlx-sync` once first. A config without the key, or one `polypus processes --print mlx` cannot read, leaves MLX off.

## Decision flows

Offer numbered options. One probe per turn when possible.

### 1. Is Polypus up?

```bash
curl -sf http://127.0.0.1:1320/health | jq .
```

- Fail → offer `go tool task serve`.
- OK but backend red → open [troubleshooting.md](troubleshooting.md) for that backend.

### 2. Which models are enabled?

```bash
curl -sS http://127.0.0.1:1320/v1/apis | jq '.apis[] | {id, models, schema}'
curl -sS http://127.0.0.1:1320/v1/apis/openai/models | jq '.data[].id'
curl -sS http://127.0.0.1:1320/v1/apis/systemone/models | jq '.data[].id'
curl -sS 'http://127.0.0.1:1320/v1/apis/openai/models?view=inventory' | jq '.data[].id'
curl -sS http://127.0.0.1:1320/v1/admin/models/allow | jq .
```

Compare to `config.yaml` `backends.*.models.allow`. OpenAI surface = chat/embed/audio/router ids; SystemOne surface = `models.systemone_allow` (default `typesafe/jev`). The model lists come from the inventory cache, as of the last refresh (serve warm-up, then every `POLYPUS_MODELS_REFRESH_INTERVAL`); a request dials a backend only when it has no cached entry yet. `GET /v1/admin/models/allow` is overlay-file contents only (runtime extras), not enabled list and not `?view=inventory`.

To enable a model at runtime, send JSON (`--json` sets `Content-Type: application/json`). The gateway answers 415 to any other Content-Type and 403 to a cross-site browser `Origin`, so a web page cannot change the allow list; adding a model refreshes that backend's cached list at once:

```bash
curl -sS --json '{"backend":"<id>","model":"<downstream>"}' http://127.0.0.1:1320/v1/admin/models/allow
```

### 3. Smoke all Cloudflare channels

Hermetic L1 smoke builds `cmd/polypus`, starts a temp gateway with a mock Cloudflare backend, and runs probes (no `go tool task serve`):

```bash
go tool task smoke-all
# or: go test -tags=integration -count=1 ./internal/smoke/integration
```

Runs chat (granite-4.0-h-micro), TTS (aura), STT (nova), and systemone (`typesafe/jev`). On **push to main**, CI runs the same package with `POLYPUS_SMOKE_LIVE=1` and secrets `CF_AI_API_KEY` / `CF_ACCOUNT_ID` against real Workers AI.

### 3a. Smoke chat only (L1 transport)

```bash
go tool task smoke-chat
```

Default model: `cf_local/@cf/ibm-granite/granite-4.0-h-micro` (override with `POLYPUS_CHAT_SMOKE_MODEL`).

### 3b. Smoke named router (when `routers:` configured)

Run after step 3a when `/v1/models` lists `router/…` ids or `~/.config/polypus/config.yaml` has `routers:` with a composed (`stage_router`) entry:

```bash
go tool task smoke-router
```

Default model: `router/investigator` (override with `POLYPUS_ROUTER_SMOKE_MODEL`).

- **503 / switchyard unavailable** → check `/health/backends` for `"id":"switchyard"`; ensure Switchyard is in the stack (`POLYPUS_SWITCHYARD=1`, default). Restart with `go tool task serve-down && go tool task serve`.
- **Passthrough only** (e.g. `router/scribe`) → `POLYPUS_ROUTER_SMOKE_MODEL=router/scribe go tool task smoke-router`; Switchyard not required (`POLYPUS_SWITCHYARD=0` OK).

`/health/backends` probing Switchyard is **not** a substitute for this smoke; it only checks `:4000/health`.

Router smoke integration requires Switchyard routing metadata: response header `x-model-router-selected-model` (or body `model` = served leaf). `polypus.Smoke` Options `RequireSelectedModel` and `AllowedSelectedModels` enforce that leaf is present and in the configured capable/efficient set.

**Tracing:** On composed router chat, the gateway `polypus.router` span sets `polypus.downstream_model` when Switchyard returns selected-model metadata. Switchyard child spans already record `gen_ai.request.model` on `libsy.client_call`. Gateway and Switchyard export to `polypus-otelcol` through `POLYPUS_OTLP_ENDPOINT` (then `OTEL_EXPORTER_OTLP_ENDPOINT`), which `pc-up.sh` sets to `http://127.0.0.1:4317` when the Phoenix and HyperDX containers run; with neither set there is no OTLP export; the collector copies all traces to HyperDX and OpenInference / `gen_ai.*` spans to Phoenix.

**Gemini / Bifrost chat (leaf backends):** When the client sends W3C `traceparent`, Phoenix should show `polypus.chat` on the same trace as the client span, plus Bifrost LLM child spans (for example `chat_completion_stream <model>`). Bifrost v1.8.4 does not expose an injectable Google HTTP client, so there is no timed `CLIENT POST generativelanguage.googleapis.com` span; Gemini hops instead carry a synthetic `url.full` on the Bifrost child (`generativelanguage.googleapis.com`, query `key=REDACTED`). Per chunk, compare `polypus.bifrost.stream_chunk` events on `polypus.chat`: `polypus.stream.raw_sha256` / `raw_present` (Google `RawResponse`, usually final chunk only), `polypus.stream.openai_sha256` (Bifrost OpenAI JSON before sanitize), and `polypus.stream.sse_action` (`forward`, `rewrite_usage`, or `drop`). Set `POLYPUS_STREAM_CHUNK_DEBUG=true` only for short captures; previews are capped and URL-redacted.

### 3c. Smoke OpenAI batch facade

Requires a Cloudflare extension backend (batch is on by default for those backends unless `batch_backend.enabled: false`) and a Workers AI batch-capable model on the allow list. Not part of `go tool task smoke-all` (async poll can take minutes).

```bash
go tool task smoke-batch
```

Default model: `cf_local/@cf/google/gemma-4-26b-a4b-it`. Integration test `TestSmokeBatch` probes upload JSONL (`POST /v1/files`), create a batch (`POST /v1/batches`), poll until terminal, then check output file content for the smoke `custom_id`.

### 3d. Smoke systemone (TypeSafe / Jev)

Requires `systemone_backend` enabled and `typesafe/jev` on the allow list. The CLI dials the gateway; Cloudflare credentials come from config `secrets:` plus keyring or process env on **serve**, not from the smoke shell:

```bash
go tool task smoke-systemone
```

Clients speak TypeSafe wire format at `POST /v1/systemone` (point `TYPESAFE_BASE_URL` at `:1320`).

### 4. Smoke audio

Default path is **cf_local** (`go tool task smoke` / `go tool task smoke-stt` use hermetic mock Cloudflare). MLX model ids (`go tool task smoke-local`, `go tool task smoke-stt-local`, `go tool task smoke-higgs`) use hermetic mock MLX in integration tests (no `go tool task serve`):

```bash
go tool task smoke
go tool task smoke-stt
go tool task smoke-local
go tool task smoke-stt-local
go tool task smoke-higgs
```

### 5. Full model matrix

See [harness.md](harness.md). L1 runs in this repo; L2/L3 may require host tooling.

### 6. model_not_allowed / model_not_in_inventory

- POST inference returns 400 `model_not_allowed` when the slug is not in `models.allow`.
- Landing **Allow model (inventory check)** returns 400 `model_not_in_inventory` when the slug is not in upstream inventory for that backend (503 if inventory fetch failed empty).
- Fix allow: add to `models.allow`, use prefixed id (`cf_local/...`, `gemini_studio/...`), or POST allow after inventory lists the slug.
- When adding backends or inventory code, load [polypus-backend-inventory/SKILL.md](../polypus-backend-inventory/SKILL.md).
- If a host job cites a model id that the allow-list blocks, align host config with Polypus `config.yaml`.

### 7. Empty content / XML parse fail

See [thinking-policy.md](thinking-policy.md). Run L2 harness when host provides it. Check Phoenix http://127.0.0.1:6006 and `logs/inference-failures/<trace_id>.json` (olly dump).

### 8. cf_local down

- Probe: `curl -sS 'http://127.0.0.1:1320/v1/apis/openai/models?view=inventory' | jq '.data | length'`
- Needs: `cf_local` in `config.yaml`, `secrets:` listing `CF_AI_API_KEY` and `CF_ACCOUNT_ID`, and those values in the process environment **or** OS keyring (`polypus secret set`). Env and `stack/.env` still win. Compose / GitLab inject env only (no keyring in the container).

### 9. gemini_studio down

- Probe inventory: `curl -sS 'http://127.0.0.1:1320/v1/apis/openai/models?view=inventory' | jq '.data[] | select(.id | startswith("gemini_studio/"))'`
- Gemini inventory syncs `GET .../v1beta/openai/models` (Bearer); omit chat `base_url`. Catalog refreshes on serve warmup and `POLYPUS_MODELS_REFRESH_INTERVAL` (default 30m). See [config-reference.md](config-reference.md) and [polypus-backend-inventory/SKILL.md](../polypus-backend-inventory/SKILL.md).
- Needs: `extension: gemini` backend, `GEMINI_API_KEY` in env or keyring (`polypus secret set GEMINI_API_KEY` when listed under `secrets:`). Serve fail-closes on startup when the gemini remote backend is configured but the bearer env is missing (same pattern as other remotes).

### 10. lm_studio down

- LM Studio is external; user starts it on `:1234`.
- Probe: `curl -sf http://127.0.0.1:1234/v1/models | jq .`

## Config edits

- Bootstrap: `go tool task init` or `polypus init` (writes `~/.config/polypus/config.yaml` if missing). **MUST NOT** treat a manual `cp config.yaml.example` as the default setup.
- Cloudflare (local machine): uncomment `secrets:` (`CF_AI_API_KEY`, `CF_ACCOUNT_ID`) and the `cf_local` backend in that file, then:
  ```bash
  polypus secret set CF_AI_API_KEY
  polypus secret set CF_ACCOUNT_ID
  ```
  `secret set` refuses names that are not listed under `secrets:` in the live config. Omit `secrets:` for MLX-only so the keyring is never queried. Docker Compose / Windows GitLab: put `CF_*` in the container env (SOPS); do not use the host keyring inside Linux containers. `polypus deploy` reads each deploy secret from the shell, then keyring service `polypus-<identifier>`, then the optional SOPS file `~/.config/polypus-<identifier>/secrets.enc.yaml` (age key from `SOPS_AGE_KEY`, `SOPS_AGE_KEY_FILE` or the SOPS default key file), and sets none of them in its own environment. A shell value that differs from the keyring is a conflict: a terminal prompt settles it for the run, and without a terminal the command exits 2. `--secrets-from env|keyring` or `POLYPUS_SECRETS_FROM` chooses ahead; CI on a runner without a keyring uses `POLYPUS_SECRETS_FROM=env`.
- After YAML `backends`, `routers:`, or secrets change: restart gateway in process-compose TUI (or `go tool task serve-down && go tool task serve`). Runtime allow via `GET /` form or `POST /v1/admin/models/allow` does **not** require restart.
- Gateway access keys (optional): `polypus admin-key generate --name ops --yes`. When at least one key exists, the whole gateway (except `GET /health`, which returns only `{"status":"ok"}`) requires `Authorization: Bearer ppk...`, `X-Api-Key`, or HTTP Basic (password = the key). Empty key store = open. Allow POST is inventory-gated only (no per-route key).
- With `cf_local` configured, serve fail-closes on startup if Cloudflare Model Search ping fails (fix `secret set` / env; MLX-only configs skip this probe). Remote backends (including `extension: gemini` and OpenRouter) must resolve `auth.bearer_env` at startup.
- **MUST NOT** add non-loopback backend URLs when `reject_non_loopback_backends` applies.

## Observability

- Container image pins (Phoenix, HyperDX, otelcol): `images.env` at repo root (`PHOENIX_IMAGE`, `HYPERDX_IMAGE`, `OTELCOL_IMAGE`). **MUST NOT** use `:latest`. `scripts/pc-up.sh` sources this file before `docker compose`; keep the same tags in your deploy `images.env` when you maintain both trees.
- Phoenix UI: http://127.0.0.1:6006 (LLM / OpenInference). Homelab deploy: `https://polypus-<name>.<tailnet>:6006` (Tailscale Serve TLS).
- HyperDX UI: http://127.0.0.1:8080 (app traces / logs). Homelab deploy: `https://polypus-<name>.<tailnet>:8080`. OTLP `:4317` / `:4318` stay TCP.
- OTLP ingest (gateway, Switchyard, clients): gRPC `127.0.0.1:4317`, HTTP `127.0.0.1:4318` via `polypus-otelcol` (`otelcol.config.yaml` routing: all traces to HyperDX on `http://hyperdx:4318`; OpenInference / `gen_ai.*` spans also copied to Phoenix). ClickStack **4320** is OpAMP, not OTLP. `smoke-otel` fails closed if HyperDX is not listening on **4318** (bundled collector seed failure).
- OTel fan-out integration smoke: `go tool task smoke-otel` (sets `POLYPUS_SMOKE_OTEL=1`; Docker `phoenix`, `hyperdx`, `otelcol`; matches `go tool task serve` obs stack). It proves routing (OpenInference / `gen_ai.*` to Phoenix, all traces to HyperDX) and Phoenix **cost**: GraphQL `createModel` (same table as Settings → Models), host price sync for a unique `@cf/polypus/host-price-smoke-*` slug, plus synthetic LLM spans (`cf_local/@cf/polypus-cost-smoke-*` custom pattern, the host-synced downstream slug, and `gpt-4o` LiteLLM), then `costSummary.total.cost > 0` on each. Against a running stack: `polypus deploy smoke-collector`; with a loopback gateway (`POLYPUS_BASE_URL=http://127.0.0.1:1320`) it defaults to the local ports (`OTELCOL_OTLP_GRPC_PORT` 4317, `PHOENIX_PORT` 6006, `HYPERDX_PORT` 8080), and with no gateway named it needs `--otlp`, `--phoenix-url` and `--hyperdx-url` (or `POLYPUS_OTLP_ENDPOINT`, `PHOENIX_BASE_URL`, `HYPERDX_BASE_URL`). Homelab host: `make smoke-collector` from `polypus-local` after deploy or serve.
- No endpoint, no export: the gateway has no built-in OTLP address. `pc-up.sh` sets `POLYPUS_OTLP_ENDPOINT=http://127.0.0.1:4317` (the port follows `OTELCOL_OTLP_GRPC_PORT`) when both `POLYPUS_PHOENIX` and `POLYPUS_HYPERDX` are on and Docker runs; a gateway started any other way exports nothing until `POLYPUS_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_ENDPOINT` is set. `POLYPUS_PHOENIX` and `POLYPUS_HYPERDX` only choose which containers `pc-up.sh` starts. Use `${POLYPUS_OTLP_ENDPOINT}` for `openinference.endpoint` in client configs
- Phoenix default project retention: `PHOENIX_DEFAULT_RETENTION_POLICY_DAYS` (default `1`); `0` is infinite (Phoenix vendor default). Existing `phoenix_data` volumes keep the stored Default policy until Settings → Default Project Retention Policy is updated.
- HyperDX OTel table TTL: `HYPERDX_OTEL_EXPORTER_TABLES_TTL` (default `1h`); set `HYPERDX_OTEL_EXPORTER_RECONCILE_TABLE_TTL=true` once to rewrite existing `otel_*` table TTLs
- HyperDX ClickHouse system-log TTL: 7 days via `hyperdx.clickhouse.config.xml` (separate from OTel retention)
- Failure dumps: `logs/inference-failures/` via [olly](https://github.com/behaviorengineering/olly)
- Disable tracing: `POLYPUS_OTEL=0`
- Skip containers: `POLYPUS_PHOENIX=0`, `POLYPUS_HYPERDX=0`
- Docker probe timeout (default 3s): `POLYPUS_DOCKER_PROBE_TIMEOUT`
- Skip Docker confirm when daemon is down: `POLYPUS_DOCKER_CONTINUE=1`
- `go tool task serve-down` stops processes only; named Phoenix/HyperDX volumes are kept (pack skill `process-compose-docker`).

**CONSTRAINT: Recreate HyperDX ClickHouse only on request.** After a ClickStack image bump, an old `hyperdx_ch_data` volume can fail schema seed so HyperDX never binds OTLP on **4318**. `polypus deploy smoke-collector` then names missing `__hdx_materialized_*` columns, or HyperDX stays empty while Phoenix still has traces.

- MUST: on composed deploy, run `polypus deploy run --dry-run --recreate-hyperdx-clickhouse`, show the plan, wait for yes, then `polypus deploy run --recreate-hyperdx-clickhouse`.
- MUST: on local `go tool task serve`, remove only the Docker volume named `<project>_hyperdx_ch_data` (local compose project `polypus`), then restart HyperDX.
- MUST NOT: run `docker compose down -v`.
- MUST NOT: remove `phoenix_data`, `polypus_state`, `tailscale_state`, or `hyperdx_db`.
- MUST NOT: pass `--recreate-hyperdx-clickhouse` when `observability:` is off, or on a routine `polypus deploy run`.
- Enforcement: the conversation names the recreate flag or a volume rm of only `*_hyperdx_ch_data`; `down -v` and the other volume names are absent.
- Violation: STOP, do not remove further volumes, and rerun only the HyperDX ClickHouse recreate.

CORRECT:

```text
polypus deploy run --dry-run --recreate-hyperdx-clickhouse
# person says yes
polypus deploy run --recreate-hyperdx-clickhouse
```

PROHIBITED:

```text
docker compose down -v
docker volume rm polypus-local_phoenix_data
```
- Shared practice: skill `process-compose-docker` (cursor-packs)
- Phoenix **cost UI**: Settings → Models (LiteLLM table plus custom name patterns). Pin **`arizephoenix/phoenix:version-23.0.0`** in `images.env` for cost tracking and GenAI-to-OpenInference conversion (not `version-5.8.0`). First boot on v23 runs a **PostgreSQL migration** (ingestion pauses until it finishes); see [Phoenix 23 migration](https://arize.com/docs/phoenix/release-notes/12-2026/phoenix-23-project-evaluators-and-decisions).
- Polypus emits **`llm.token_count.*`** and Bifrost **`gen_ai.usage.*`** token details on **Bifrost LLM child spans** under the same trace as `polypus.chat`; it does **not** emit `gen_ai.usage.cost` or `bifrost.cost.*` (Phoenix owns dollar **estimates**; Bifrost catalog is not wired).
- **OpenRouter** rows in Phoenix are **estimates** only: the invoice depends on which provider OpenRouter routed to, not on the request slug alone.
- Custom Phoenix model patterns: needed for `cf_local` / `@cf/...` and MLX slugs that LiteLLM does not match out of the box.
- **Host price sync** (allow-listed `cf_local`, `openrouter`, and `deepinfra` only): when `PHOENIX_BASE_URL` is set, inventory warmup and `POLYPUS_MODELS_REFRESH_INTERVAL` (default 30m) upsert provider-scoped custom rows in Phoenix Settings → Models from the same model-list JSON the gateway already fetched. Prompt and completion `$/M` always; OpenRouter also writes `cache_read` / `cache_write` when `pricing.input_cache_read` / `input_cache_write` are present (omitted keys stay off the row; a published `"0"` is a free rate). The same rates appear as additive `pricing` on `GET /v1/models` (and `/v1/apis/openai/models`) so clients can read them without Phoenix. Optional `PHOENIX_API_KEY` when Phoenix requires auth. An empty `PHOENIX_BASE_URL` skips Phoenix upsert; inventory refresh and the models-list `pricing` field still succeed. `POST /v1/admin/models/allow` syncs the new slug after the overlay lands. Direct Gemini (`gemini_free` / `gemini_paid`) stays on Phoenix's built-in LiteLLM catalog; do not add custom rows that freeze those rates. New spans pick up a changed rate after Phoenix refreshes its model cache (on the order of seconds after `createModel` / `updateModel`).
- Air-gapped catalogs: set `PHOENIX_DISABLE_MODEL_COST_AUTO_UPDATE` only when you maintain model prices entirely offline.

## Client contract

Downstream apps MUST use `POLYPUS_BASE_URL` only (`http://127.0.0.1:1320`). Backend tables live in `~/.config/polypus/config.yaml`, not in client repos. Model ids in client job configs MUST match allow-list entries with the correct prefix.

### Resilience ownership (breaker vs retries)

**Moral:** Polypus fail-opens; clients sleep-and-retry. Do not put both jobs in one place.

| Concern | Owner | What it does |
|---------|-------|----------------|
| Circuit breaker | Polypus (`internal/gateway/upstream.Board`) | After consecutive dial failures, stops hitting a sick upstream and returns **503** (open / half-open limit). Fixed open window; not exponential backoff. |
| Retries / exponential backoff | HTTP clients | Budgeted retry only on clearly “try later” answers (**503**, **429**, honor `Retry-After` when present). |

**CONSTRAINT:** Polypus MUST own per-upstream circuit breaking for gateway dials. MUST NOT add a gateway-wide sleep-and-retry (exponential backoff) loop around chat or streamed hops.

- Enforcement: dials go through `upstream.Board.Execute`; chat/stream handlers fail fast when the breaker is open.
- Violation: remove gateway retry/sleep; keep fail-open + clear 503.

**CONSTRAINT:** Clients MUST treat retries as their concern. MUST NOT stack a blind exponential loop on every **5xx** while Polypus already shed load with **503**. MUST NOT assume Polypus will replay a request after bytes have started streaming.

- Enforcement: client HTTP stacks retry only on 503/429 (and similar retryable statuses) with a small budget; cancel with the caller context.
- Violation: strip gateway-style retry from the client; keep a budgeted “try later” policy only.

CORRECT:
```text
Breaker open → Polypus returns 503
Client waits (Retry-After or short backoff), retries once or twice, then fails
```

PROHIBITED:
```text
Polypus sleeps with exponential backoff inside the chat hop, and
the client also retries every 502/503 without a budget
```

Bifrost may expose per-provider `MaxRetries` on leaf dials; that is hop-local and optional. It is not a substitute for Polypus’s breaker, and it does not move retry ownership away from clients for end-to-end chat.

## Releases and publish-complete

**CONSTRAINT:** Treat `vX.Y.Z` as **published** only when **Auto patch release** is green through **verify** (GoReleaser binaries, Docker push, GHCR manifest inspect). MUST NOT bump consumer `images.env` or submodule pins on a half-green tag.

- On failure, GitHub opens a `ci-failure` Issue with the Actions run URL and log excerpt. Use that Issue as the local-agent queue (diagnose with `gh run view --log-failed`, fix CI, re-run Docker release if needed).
- Fleet policy: cursor-packs `manage-go-releases` publish-complete gate.

## Refresh this pack

Re-run [../BOOTSTRAP.md](../BOOTSTRAP.md) or edit shards under `ai-copilots/skills/polypus-operator/` only.
