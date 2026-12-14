# Observability graph catalog

This page lists graphs that matter for Polypus operators and the audiences described on the product site. Each row names a **status** (how you get the graph today) and a **signal** (where the data comes from in this repository).

Phoenix ships one **predefined Metrics dashboard** per project. You cannot add custom widgets in open-source Phoenix; only Arize AX has a dashboard builder. HyperDX receives all OTLP traces, logs, and metrics from `polypus-otelcol`. Switchyard exposes Prometheus on `GET /metrics` (port `:4000` in the default stack).

## Status words

| Status | Meaning |
|--------|---------|
| `phoenix-canned` | Already on the Phoenix Metrics page when data exists |
| `ingest-phoenix` | Daily Phoenix GraphQL into SQLite (`costSummary`, `topModelsByCost`, `latencyMsQuantile`, `recordCount`, annotations) |
| `ingest-hyperdx` | Daily span counts from HyperDX search into SQLite (poll inside the ~1h TTL) |
| `traces` | Query or filter OTLP spans in Phoenix or HyperDX |
| `prometheus` | Scrape Switchyard `/metrics` (see `providers/switchyard/docs/internal/metrics_reference.md`) |
| `snapshot` | Live JSON endpoint, not a time series |
| `client-emit` | Calling app must export OpenInference or W3C `traceparent` |
| `no-signal` | No attribute or metric today; do not pretend otherwise |
| `not-a-chart` | Success is setup or policy, not a graph |

## Collector routing

From `otelcol.config.yaml`:

- Spans with `openinference.span.kind`, `gen_ai.system`, or `gen_ai.operation.name` copy to **Phoenix** and **HyperDX**.
- All traces go to **HyperDX**.
- Logs and OTLP metrics go to **HyperDX** only.

## Long-term rollups (SQLite)

Phoenix (~1 day in the default stack) and HyperDX (~1 hour OTel TTL) are **live debug windows**. Month-over-month charts use **daily totals** in `$XDG_STATE_HOME/polypus/rollup.sqlite` (override with `POLYPUS_ROLLUP_DB`). The gateway UPSERTs one UTC row per day as hops complete (mix, tokens, failures by layer, hop latency, classifier fail-open delta). Inspect with `polypus rollup show --json`. For local UI work without traffic, run `polypus rollup seed` (default 7 UTC days of illustrative mix, tokens, and failures), then open the gateway landing `#graphs` section or `GET /v1/ops/graphs`. `go tool task graphs-screenshot` captures the seeded cheap-vs-strong mix card into `site/static/media/cheap-vs-strong-mix.webp` (needs Chrome and `cwebp`).

The gateway landing **Graphs** section (`GET /v1/ops/graphs`, Apache ECharts dark theme) lists every row below on the same page as the overview. Time-series cards use the full landing width; overlapping day labels are hidden. Click a chart to open a larger dialog (previous/next, Escape to close) with full UTC dates and the same series. SQLite **hop** series from gateway recording: **Traces over time** (`trace_count`); **Token usage**; **LLM errors**; **Cheap vs strong mix**; **Escalation fail-open**; **Failures by layer**; **Leaf hop latency**. The obs ingest loop polls Phoenix and HyperDX and UPSERTs **ingest** columns (watermark `ingest_cursor`). Cards that need a per-model live view still link to Phoenix (`:6006`) Metrics and span filters.

### Ingest column mapping (SQLite v3)

| Graph | Status | Store column or table |
|-------|--------|------------------------|
| Cost in USD, top models by cost or tokens | `ingest-phoenix` | `daily_rollup.cost_usd_total`; top rows `daily_model_cost` |
| Home-lab spend | `ingest-phoenix` | `daily_rollup.cost_usd_total` (same project USD series) |
| Spend on a real trajectory | `ingest-phoenix` | `daily_model_cost` (USD per model per UTC day) |
| Trace latency percentiles | `ingest-phoenix` | `latency_p50_ms`, `latency_p90_ms`, `latency_p99_ms` |
| CHAIN inventory noise vs LLM inference | `ingest-phoenix` | `chain_span_count` (`CLIENT GET`), `llm_span_count` (chat + router names) |
| Batch jobs | `ingest-phoenix` | `batch_span_count` |
| Speech, embeddings, SystemOne volume | `ingest-phoenix` | `speech_span_count`, `transcription_span_count`, `embeddings_span_count`, `systemone_span_count` |
| Tool spans and tool span errors | `ingest-phoenix` | `tool_span_count`, `tool_error_count` |
| Interventions | `ingest-phoenix` | `intervention_count` |
| Stream rewrite or drop rate | `ingest-phoenix` | `stream_drop_count` |
| 429 throttle vs 503 breaker | `ingest-phoenix` | `http_429_count`, `http_503_count` |
| Span, trace, session annotation scores | `ingest-phoenix` | `annotation_score_mean` (first annotation name when present) |
| HyperDX-only span counts (no `PHOENIX_BASE_URL`) | `ingest-hyperdx` | additive deltas on v2 span columns when Phoenix ingest is disabled |
| Traces over time | `phoenix-canned` + gateway | `trace_count` (gateway hops, not Phoenix CHAIN volume) |

---

## Already on Phoenix Metrics

Do not redesign these; use them when the signal is present.

| Graph | Seats | Status | Signal |
|-------|-------|--------|--------|
| Traces over time | all | `phoenix-canned` | Phoenix project Metrics |
| Trace latency percentiles | behavior engineer | `phoenix-canned` | Phoenix |
| Cost in USD, top models by cost or tokens | Work, behavior engineer | `ingest-phoenix`, `phoenix-canned` | Ingest: Phoenix `costSummary` / `topModelsByCost` into `cost_usd_total` and `daily_model_cost`. Live: `llm.token_count.*` on Bifrost LLM children; Settings → Models; host price sync. Polypus strips `gen_ai.usage.cost`. |
| Token usage (prompt, completion) | Work | `phoenix-canned` | Phoenix token widgets still include cache and reasoning. The landing chart is SQLite `token_prompt` and `token_completion` only. |
| LLM errors over time | behavior engineer | `phoenix-canned` | Phoenix LLM error widgets; landing chart is SQLite `llm_error_count`. |
| Tool spans and tool span errors | calling apps | `phoenix-canned`, empty until `client-emit` | Phoenix expects `openinference.span.kind` TOOL. Gateway maps only Bifrost `LLMCall` to LLM; other kinds become CHAIN (`internal/observability/bifrost_tracer.go`). |
| Span, trace, session annotation scores | behavior engineer | `phoenix-canned`, empty until scored | Phoenix annotations UI or API, not gateway export |

### Illustrative shape, not observed data

Traces over time can fill. Tool spans and annotation scores stay flat until TOOL spans or annotations exist.

```mermaid
xychart-beta
    title "Traces over time vs empty tool spans"
    x-axis ["00:33", "00:53", "01:13", "01:33", "01:53"]
    y-axis "Count" 0 --> 20
    line [4, 6, 5, 9, 7]
    line [0, 0, 0, 0, 0]
```

First series: traces. Second series: tool spans (zero until clients emit TOOL).

---

## Work: allowance and routing

Success they would point at: easy on cheap, hard on strong, spend inside allowance ([site/data/guide.yaml](../site/data/guide.yaml) "Cheap or strong").

| Graph | Status | Signal |
|-------|--------|--------|
| Cheap vs strong mix over time | `traces` | `polypus.downstream_model`, `polypus.router_name` on `polypus.router`; Switchyard `gen_ai.request.model` on `libsy.client_call`; optional `switchyard_requests_total{model}` and `tier` |
| Spend on a real trajectory | `traces`, `phoenix-canned` | Token attrs + Phoenix cost, split by `polypus.downstream_model` |
| Allowance remaining | `no-signal` | No work allowance or budget cap in Polypus; use cost over time as proxy |
| Escalation or classifier fail-open | `prometheus` | `switchyard_classifier_fail_open_total{judge_model,reason}` (some routing-tier decisions may be missing from `/metrics`; see Switchyard known issues) |
| 429 throttle vs 503 breaker | `traces` | `polypus.failure.layer` (`cloudflare`, `polypus_breaker`, `switchyard`, `leaf`), `polypus.failure.http_status`, `polypus.circuit_breaker.state` (`internal/observability/dial_failure.go`) |
| Breaker board | `snapshot` | `GET /health/upstreams` (`state`, `failure_rate`) |

### Illustrative shape, not observed data

**Cheap vs strong mix**

```mermaid
xychart-beta
    title "Cheap vs strong mix over time"
    x-axis ["00:00", "04:00", "08:00", "12:00", "16:00", "20:00"]
    y-axis "Turns" 0 --> 100
    line [82, 78, 70, 58, 52, 48]
    line [8, 14, 22, 34, 40, 44]
```

**Spend on trajectory (USD)**

```mermaid
xychart-beta
    title "Spend on a real trajectory USD"
    x-axis ["00:00", "04:00", "08:00", "12:00", "16:00", "20:00"]
    y-axis "USD" 0 --> 12
    line [1.2, 1.4, 2.1, 3.8, 4.6, 5.1]
    line [0.4, 0.5, 0.6, 0.7, 0.8, 0.9]
```

**429 cloudflare vs 503 polypus_breaker**

```mermaid
xychart-beta
    title "429 cloudflare vs 503 polypus_breaker"
    x-axis ["00:00", "04:00", "08:00", "12:00", "16:00", "20:00"]
    y-axis "Error hops" 0 --> 15
    line [0, 1, 0, 6, 8, 2]
    line [0, 0, 0, 1, 4, 1]
```

---

## Behavior engineer: compose, then see the break

Success they would point at: which model was cheaper, where the trajectory went wrong ([site/data/guide.yaml](../site/data/guide.yaml) "Where it broke").

| Graph | Status | Signal |
|-------|--------|--------|
| Failures by layer over time | `traces` | `polypus.failure.layer` on error spans |
| Leaf hop latency (max, mean) | `traces`, `prometheus` | SQLite `hop_max_ms` and `hop_sum_ms`/`hop_count`; live LLM span duration and `switchyard_model_call_latency_ms{model}` stay in Phoenix/Prometheus |
| Interventions (reasoning merge, SSE drop) | `traces` | Event `polypus.intervention`, `polypus.intervention.code` (`internal/observability/intervention.go`) |
| Stream rewrite or drop rate | `traces` | Event `polypus.bifrost.stream_chunk`, `polypus.stream.sse_action` (`forward`, `rewrite_usage`, `drop`) (`internal/observability/stream_chunk.go`) |
| CHAIN inventory noise vs LLM inference | `ingest-hyperdx`, `traces` | HyperDX span counts into `chain_span_count` / `llm_span_count`; CHAIN `polypus CLIENT GET` vs LLM `polypus.chat` / `polypus.router` |
| Failure dump | `snapshot` | `GET /debug/failures/<trace_id>` (olly JSON on disk under `logs/inference-failures/`) |

### Illustrative shape, not observed data

**Failures by layer**

```mermaid
xychart-beta
    title "Failures by polypus.failure.layer"
    x-axis ["leaf", "cloudflare", "polypus_breaker", "switchyard"]
    y-axis "Error spans in window" 0 --> 20
    bar [14, 8, 3, 5]
```

**Leaf hop latency**

```mermaid
xychart-beta
    title "Leaf hop latency max and mean ms"
    x-axis ["00:00", "04:00", "08:00", "12:00", "16:00", "20:00"]
    y-axis "Milliseconds" 0 --> 8000
    line [7100, 6800, 7200, 6900, 7500, 7100]
    line [420, 500, 480, 610, 590, 550]
```

**CHAIN polls vs LLM chat hops**

```mermaid
xychart-beta
    title "CHAIN inventory polls vs LLM chat hops"
    x-axis ["00:00", "04:00", "08:00", "12:00", "16:00", "20:00"]
    y-axis "Spans" 0 --> 200
    line [40, 80, 120, 90, 70, 60]
    line [2, 3, 8, 5, 4, 6]
```

---

## Home: devices and keys

Success they would point at: one base URL, keys not on devices ([site/data/guide.yaml](../site/data/guide.yaml) "Keys" and "Your devices").

| Graph | Status | Signal |
|-------|--------|--------|
| One address reachable | `snapshot` | `GET /health` → `{"status":"ok"}` |
| Backends up | `snapshot` | `GET /health/backends` |
| Home-lab spend | `ingest-phoenix`, `phoenix-canned` | Same `cost_usd_total` ingest series as Work |
| Traffic per device or per app | `no-signal` | `polypus admin-key generate --name` stores key names; names are not span attributes |
| Keys off devices | `not-a-chart` | Deploy and keyring setup success |

### Illustrative shape, not observed data

Home layout is snapshot-first, not a mix chart.

```mermaid
flowchart LR
  health["GET /health status ok"]
  backends["GET /health/backends"]
  spend["Phoenix cost same as Work"]
  missing["per device traffic no-signal"]
  keys["keys off devices not-a-chart"]
  health --> backends
  backends --> spend
  spend --> missing
  spend --> keys
```

---

## Apps that call Polypus

Apps, agents, and n8n flows use `POLYPUS_BASE_URL`. Clients SHOULD send W3C `traceparent` and set `openinference.endpoint` from `${POLYPUS_OTLP_ENDPOINT}`.

| Graph | Status | Signal |
|-------|--------|--------|
| End-to-end trace join | `client-emit` | Client parent span + gateway `polypus.chat` when `traceparent` is sent (`internal/observability/otel.go` `WrapHandler`) |
| Client TOOL or AGENT next to gateway LLM | `client-emit` | Phoenix TOOL widgets; gateway does not emit TOOL |
| Client retries on 503 or 429 | `client-emit` | Gateway records the hop; retry count is client-side |
| Time to first token | `traces` (gap) | Stream events have `polypus.stream.chunk_index`; no dedicated first-token metric |
| Batch jobs | `ingest-hyperdx`, `traces` | Ingest: `batch_span_count`; spans `polypus.batch.*` |
| Speech, embeddings, SystemOne volume | `ingest-hyperdx`, `traces` | Ingest: `speech_span_count`, `transcription_span_count`, `embeddings_span_count`, `systemone_span_count` |

### Illustrative shape, not observed data

```mermaid
sequenceDiagram
  participant App
  participant Gateway
  participant Leaf
  App->>Gateway: chat plus W3C traceparent
  Gateway->>Leaf: polypus.chat LLM
  Leaf-->>Gateway: tokens on Bifrost child
  Gateway-->>App: OpenAI chunk
  Note over App: TOOL spans only if the app exports them
```

Without `traceparent`, Phoenix shows gateway spans only. Without client TOOL spans, canned tool widgets stay empty.

---

## Related docs

- [Run your own Polypus](setup.md) (Phoenix `:6006`, HyperDX `:8080`, OTLP `:4317`)
- [Operator observability](../ai-copilots/skills/polypus-operator/SKILL.md) (traces, cost sync, failure dumps)
- [Switchyard metrics reference](../providers/switchyard/docs/internal/metrics_reference.md) (Prometheus names)