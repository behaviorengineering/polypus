# Polypus config reference

## Config path

| Priority | Path |
|----------|------|
| 1 | `POLYPUS_CONFIG` (explicit) |
| 2 | `~/.config/polypus/config.yaml` (`$XDG_CONFIG_HOME/polypus/config.yaml` when set) |
| 3 | `$POLYPUS_ROOT/config.yaml` or cwd `config.yaml` (dev fallback) |

Bootstrap: `polypus init` or `go tool task init` (writes `~/.config/polypus/config.yaml` at mode `0600` when missing). Declare `secrets:` in config (env var names only); Polypus loads those from the OS keyring when unset. `polypus secret set` stores a value only if that name is already in `secrets:`. Env and `.env` still win at runtime. Omit `secrets:` for local-only stacks to avoid keyring access. Docker Compose deploy (the gateway YAML `polypus deploy init` writes) omits `secrets:`; inject `CF_*` via compose env (runner `export-env` / SOPS), not the container keyring.

CI: PRs run hermetic `go test -tags=integration` (temp config from `internal/smoke/integration`). Push to **main** runs live integration with `POLYPUS_SMOKE_LIVE=1` and `CF_AI_API_KEY` / `CF_ACCOUNT_ID` secrets.

## Ports

| Service | Default | Role |
|---------|---------|------|
| Gateway | `127.0.0.1:1320` | Public OpenAI `/v1/*`; `POLYPUS_BASE_URL` |
| Switchyard | `127.0.0.1:4000` | Composed named routers (`stage_router`) |
| MLX | `127.0.0.1:1322` | Local TTS/STT (Apple Silicon) |
| LM Studio | `127.0.0.1:1234` | External; chat, vision, embed |
| Phoenix UI | `127.0.0.1:6006` | Trace viewer (LLM / OpenInference spans) |
| HyperDX UI | `127.0.0.1:8080` | APM traces and logs |
| OTLP ingest | `127.0.0.1:4317` (gRPC), `127.0.0.1:4318` (HTTP) | `polypus-otelcol` fan-out to HyperDX and Phoenix |

Cloudflare (`cf_local`) has no separate port; it runs in-process when configured with CF credentials. CF TTS/STT enter Bifrost; a PreLLMHook plugin short-circuits them onto `/ai/run` (Workers AI has no `/ai/v1/audio/*`).

## Environment (common)

```env
POLYPUS_HOST=127.0.0.1
POLYPUS_PORT=1320
POLYPUS_BASE_URL=http://127.0.0.1:1320   # client URL; also Switchyard leaf callback when set (Compose: http://gateway:1320)
POLYPUS_MLX_HOST=127.0.0.1    # any MLX variable, or serve --backend, replaces backends.mlx_local.base_url;
POLYPUS_MLX_PORT=1322         # leave them unset to keep the config's URL
POLYPUS_PHOENIX=1             # go tool task serve: start the Phoenix container (0 skips it); it sets no OTLP endpoint
POLYPUS_HYPERDX=1             # go tool task serve: start the HyperDX container (0 skips it)
POLYPUS_ENABLE_MLX=           # go tool task serve: 1 or 0 overrides processes.mlx; MLX stays off unless one says on
POLYPUS_OTLP_ENDPOINT=        # OTLP collector (then OTEL_EXPORTER_OTLP_ENDPOINT); neither set means no export.
                              # pc-up.sh sets http://127.0.0.1:4317 when Phoenix and HyperDX both run
POLYPUS_OTEL=1
POLYPUS_SWITCHYARD=1          # 0 skips Switchyard process in go tool task serve
POLYPUS_SWITCHYARD_BASE_URL=  # override Switchyard probe/render target (tests/ops)
POLYPUS_SWITCHYARD_CONFIG=    # override generated routes.toml path
CF_AI_API_KEY=...
CF_ACCOUNT_ID=...
```

Speech smoke: cf_local via `go tool task smoke` / `go tool task smoke-stt`; MLX paths via `go tool task smoke-local` / `go tool task smoke-stt-local` / `go tool task smoke-higgs` (hermetic mock MLX in integration tests). Override with `POLYPUS_DEFAULT_MODEL`, `POLYPUS_DEFAULT_STT_MODEL`, `POLYPUS_DEFAULT_VOICE`, or `POLYPUS_SMOKE_OUT` for TTS file output.

## config.yaml structure

```yaml
secrets:
  - CF_AI_API_KEY
  - CF_ACCOUNT_ID
  - DEEPINFRA_API_KEY
chat_backend:
  enabled: true
  default: cf_local
vision_backend:
  enabled: true
  default: cf_local
embed_backend:
  enabled: true
  default: lm_studio
tts_backend:
  enabled: true
  default: cf_local
stt_backend:
  enabled: true
  default: cf_local
proxy_backend:
  enabled: true
  default: cf_local
timeouts:
  min: 5s
  max: 900s
  chat: 120s
  chat_thinking: 600s
  vision: 300s
  embed: 15s
  speech: 180s
  backends:
    cf_local:
      chat: 60s

backends:
  cf_local:
    remote: true
    extension: cloudflare
    base_url: https://api.cloudflare.com/client/v4/accounts/${CF_ACCOUNT_ID}/ai/v1
    auth:
      bearer_env: CF_AI_API_KEY
    capabilities: [chat, vision, tts, stt, voices, systemone]
    models:
      sync: true
      allow: [...]
      systemone_allow: [typesafe/jev]  # optional; defaults to typesafe/jev for SystemOne catalog surface
  lm_studio:
    base_url: http://127.0.0.1:1234/v1
    capabilities: [chat, vision, embed]
    models:
      sync: true
      allow: [...]
  gemini_studio:
    remote: true
    extension: gemini
    auth:
      bearer_env: GEMINI_API_KEY
    capabilities: [chat]
    models:
      sync: true
      allow:
        - gemma-4-26b-a4b-it
        - gemma-4-31b-it
  openrouter:
    remote: true
    base_url: https://openrouter.ai/api/v1
    auth:
      bearer_env: OPENROUTER_API_KEY
    extra_headers:
      HTTP-Referer: https://example.com
      X-Title: Polypus
    capabilities: [chat]
    models:
      sync: true
      allow: [...]
      # extra_body merges into the OpenRouter chat JSON when the client omitted
      # that top-level key. The client's own service_tier or provider object wins.
      # extra_body:
      #   openai/gpt-6-luna:
      #     service_tier: flex
      #     provider:
      #       only: [openai]
  deepinfra:
    remote: true
    base_url: https://api.deepinfra.com/v1/openai
    auth:
      bearer_env: DEEPINFRA_API_KEY
    capabilities: [chat, vision]
    models:
      sync: true
      allow: [...]
```

`extension: typesafe` uses Bifrost's Typesafe provider for `POST /v1/systemone` (jev models). Omit `base_url` for its default host (`https://api.typesafe.ai`); a custom `base_url` is the origin, with or without `/v1`.

`extension: gemini` uses Bifrost native `generateContent` (Google AI Studio). Omit `base_url` so Bifrost uses the Developer API default. Setting `https://generativelanguage.googleapis.com/v1beta` makes Bifrost send OpenAI chat JSON to the native API (502: unknown `messages` / `max_tokens`). Generic remote OpenAI backends cannot point at `generativelanguage.googleapis.com`; only `extension: gemini` may.


Capability defaults use `*_backend` blocks (`enabled` + `default`): `chat_backend`, `vision_backend`, `embed_backend`, `tts_backend`, `stt_backend`, `proxy_backend`, `systemone_backend`, `batch_backend`. Set `enabled: false` (or omit, except batch) to skip a capability. Remote backends (`remote: true`) load when listed in config and their `auth.bearer_env` is set in the environment (possibly filled from the OS keyring for names in `secrets:`). `proxy_backend` covers voices and may inherit `tts_backend.default` when enabled with an empty default. `systemone_backend` fronts `POST /v1/systemone` (TypeSafe/Decider wire; Cloudflare `typesafe/jev` via `/ai/run`). `batch_backend` is on by default when a backend uses `extension: cloudflare`: omitting the block (or omitting `batch` on that backend's `capabilities`) still enables OpenAI `/v1/files` and `/v1/batches` mapped to Cloudflare Workers AI async batch (JSONL under `POLYPUS_BATCH_DIR` or `~/.local/state/polypus/batch`). Set `batch_backend.enabled: false` to turn it off. `POST /v1/batches/{id}/cancel` returns HTTP 501 because Workers AI has no cancel API.

Client header `X-Polypus-Timeout` (duration or seconds) clamps to `timeouts.min`..`timeouts.max` (5s to 900s).

## Model ids

- Gateway rewrites ids as `backend_id/downstream-model`.
- Examples: `cf_local/@cf/google/gemma-4-26b-a4b-it`, `gemini_studio/gemma-4-26b-a4b-it`, `openrouter/google/gemma-4-26b-a4b-it:free`, `deepinfra/google/gemma-4-26B-A4B-it`, `deepinfra/google/gemma-4-31B-it`, `lm_studio/allenai/olmocr-2-7b`, `cf_local/typesafe/jev`.
- OpenRouter inventory sync (`models.sync: true` with `base_url` host `openrouter.ai` or `*.openrouter.ai`) appends `output_modalities=all` on the upstream models list request so speech and other non-text slugs appear in inventory; `models.allow` remains the inference gate.
- DeepInfra inventory sync (`models.sync: true` with `base_url` host `deepinfra.com`, `api.deepinfra.com`, or `*.deepinfra.com`) lists `GET {origin}/v1/openai/models` with the backend bearer. Chat `base_url` stays `https://api.deepinfra.com/v1/openai`. Bifrost strips `/v1/openai` and posts `POST {origin}/v1/chat/completions` (same catalog as `/v1/openai/chat/completions`). Do not set chat `base_url` to `https://api.deepinfra.com/v1`. `models.allow` remains the inference gate.
- Gemini inventory sync (`extension: gemini`, `models.sync: true`, default) lists `GET https://generativelanguage.googleapis.com/v1beta/openai/models` with the backend bearer. Omit chat `base_url`; inventory uses that URL only. Serve warmup and `POLYPUS_MODELS_REFRESH_INTERVAL` (default `30m`; `off` or `0` disables the ticker) refresh catalogs; `models.allow` remains the inference gate. `POST /v1/admin/models/allow` checks live inventory, not YAML allow alone.
- Named routers: `router/<name>` (e.g. `router/investigator`, `router/scribe`).
- No prefix → capability default backend applies.

## Named routers

Configure under `routers:` in `config.yaml`. Public model id is always `router/<yaml-key>`.

| Route type | Handler | Switchyard TOML |
|------------|---------|-----------------|
| `passthrough` | Polypus leaf proxy | omitted |
| `stage_router` | Bifrost provider `switchyard` to `:4000` | emitted |
| `llm_classifier` (`mode: custom`) | Bifrost provider `switchyard` to `:4000` | emitted |

Generated Switchyard config: `~/.cache/polypus/switchyard/routes.toml` (override with `switchyard.config_path`). Regenerated at gateway startup and by `polypus switchyard-render`. See [docs/switchyard/llm-classifier-custom.md](../../../docs/switchyard/llm-classifier-custom.md) for custom classifier fields.

```yaml
switchyard:
  base_url: http://127.0.0.1:4000

routers:
  investigator:
    capability: chat
    route:
      type: stage_router
      picker: efficient_first
      confidence_threshold: 0.5
      capable: cf_local/@cf/zai-org/glm-4.7-flash
      efficient: lm_studio/qwen2.5-7b
  scribe:
    capability: chat
    route:
      type: passthrough
      target: cf_local/@cf/google/gemma-4-26b-a4b-it
```

Backend id `router` is reserved. Composed routers return **503** when Switchyard is down (no fallback).

Build Switchyard: `go tool task build` (Rust toolchain per `providers/switchyard/rust-toolchain.toml`).

## API discovery and model catalogs

| HTTP | Returns |
|------|---------|
| `GET /v1/apis` | JSON `api_catalog` with links to each API surface, model list URLs, and schema documents |
| `GET /v1/apis/openai/openapi.yaml` | OpenAPI 3 subset of gateway OpenAI-compatible routes |
| `GET /v1/apis/systemone/schema.json` | JSON Schema for `POST /v1/systemone` request body (404 when `systemone_backend` disabled) |

## Inventory vs enabled

| HTTP | Returns |
|------|---------|
| `GET /v1/apis/openai/models` | **Enabled** OpenAI-surface models (`models.allow` when set); excludes SystemOne / JEV ids |
| `GET /v1/apis/systemone/models` | **Enabled** SystemOne models (`models.systemone_allow`, default `typesafe/jev`) |
| `GET /v1/models` | Legacy alias of `GET /v1/apis/openai/models` (`Link: </v1/apis/openai/models>; rel="canonical"`). Additive `pricing` (`prompt`, `completion`, optional `cache_read` / `cache_write`, `unit: usd_per_million_tokens`) when the backend list published rates (`cf_local`, `openrouter`, `deepinfra`). |
| `GET /v1/apis/openai/models?view=inventory` | Full synced upstream catalog for the OpenAI surface |
| `GET /v1/apis/systemone/models?view=inventory` | Inventory view for SystemOne-classified models |
| POST inference | 400 `model_not_allowed` if not in allow list |
| `GET /v1/admin/models/allow` | **Overlay file only** (`models-allow-overlay.yaml` contents, including slugs already in git YAML; not enabled list, not `?view=inventory`) |
| `POST /v1/admin/models/allow` | Add one model to `models.allow` when it exists in inventory (no separate allow key; optional gateway access key when store is non-empty) |
| `GET /` | Landing hub with allow form (backend + model) posting to `/v1/admin/models/allow` |

Optional cache: `POLYPUS_MODELS_CACHE` or `~/.cache/polypus/models-inventory.json`. On `polypus serve` startup (after CF credential probe), the gateway warms enabled model catalogs into that cache (`POLYPUS_MODELS_WARMUP=off` to skip).

### Runtime allow overlay and gateway access keys

| Env | Default path | Role |
|-----|----------------|------|
| `POLYPUS_MODELS_ALLOW_OVERLAY` | `~/.local/state/polypus/models-allow-overlay.yaml` | Extra `models.allow` entries (additive; not in git config) |
| `POLYPUS_ADMIN_KEYS` | `~/.local/state/polypus/admin-api-keys.json` | Hashed gateway access keys (`polypus admin-key` CLI) |
| `POLYPUS_ROLLUP_DB` | `~/.local/state/polypus/rollup.sqlite` | Daily observability rollups for the gateway landing Graphs section (`polypus rollup show`) |

`GET /v1/admin/models/allow` returns `{"object":"allow_overlay","backends":{...}}` with downstream slugs per backend (empty `backends` when the overlay file is missing). Probe: `curl -sS http://127.0.0.1:1320/v1/admin/models/allow`.

`POST /v1/admin/models/allow` body: `{"backend":"cf_local","model":"@cf/..."}`, sent as `Content-Type: application/json` (`curl -sS --json '{"backend":"<id>","model":"<downstream>"}' http://127.0.0.1:1320/v1/admin/models/allow`); any other Content-Type gets 415 and a cross-site browser `Origin` gets 403. The model must appear in backend inventory; the backend must have `models.allow` configured. No dedicated allow Bearer.

When `admin-api-keys.json` contains at least one key, all routes except `GET|HEAD /health` require a gateway access key: `Authorization: Bearer ppk.<id>.<secret>`, `X-Api-Key`, or HTTP Basic (password = the full `ppk...` token). Plaintext keys print once on `polypus admin-key generate` or `rotate`. `/health` returns only `{"status":"ok"}`. `/health/backends` and `/health/upstreams` name backend URLs and dial upstreams, so they need the key like any other route.

Overlay POST and key-file changes take effect without restarting `polypus serve`. YAML `backends`, `routers:`, and secrets still require a gateway restart.

## Data directories (XDG)

| Path | Role |
|------|------|
| `~/.config/polypus/config.yaml` | Router config |
| `~/.cache/polypus/models-inventory.json` | Model inventory cache |
| `~/.cache/polypus/switchyard/routes.toml` | Generated Switchyard routes (from `routers:`) |
| `~/.local/state/polypus/models-allow-overlay.yaml` | Runtime allow overlay |
| `~/.local/state/polypus/admin-api-keys.json` | Gateway access key hashes |
| `~/.local/state/polypus/process-compose.sock` | process-compose control socket |

## Capabilities routing

| Capability | Route | Typical backend |
|------------|-------|-----------------|
| chat | `POST /v1/chat/completions` | `cf_local`, `lm_studio` |
| vision | `POST /v1/chat/completions` (images) | `cf_local`, `lm_studio` |
| embed | `POST /v1/embeddings` | `lm_studio` |
| tts | `POST /v1/audio/speech` | `mlx_local`, `cf_local` |
| stt | `POST /v1/audio/transcriptions` | `mlx_local`, `cf_local` |
| systemone | `POST /v1/systemone` | `cf_local` (TypeSafe / JEV via `/ai/run`); OpenRouter Deciders via Bifrost `Decision` to `/api/alpha/decisions` when backend id is `openrouter` and `capabilities` includes `systemone`; Typesafe's own API via Bifrost `Decision` to `/v1/systemone` with `extension: typesafe`. Any other backend with `systemone` fails config load |

Router picks: (1) model prefix `backend_id/...`, else (2) `default_*_backend`.

## Policy

Optional `policy:` block (defaults shown):

```yaml
policy:
  reject_non_loopback_backends: true   # local backends must bind loopback
```

When `reject_non_loopback_backends: false`, local backends may use LAN URLs; direct OpenAI/Anthropic hosts remain blocked.

Host applications point `POLYPUS_BASE_URL` at the gateway only; backend tables stay in `~/.config/polypus/config.yaml`.
