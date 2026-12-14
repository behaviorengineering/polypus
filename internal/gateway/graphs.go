package gateway

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/gateway/landing"
	"github.com/behaviorengineering/polypus/internal/rollup"
)

// phoenixDefaultProjectRelayID is Phoenix 22's Relay global id for row
// Project:1 (StdEncoding of "Project:1"), the default project on a fresh volume.
const phoenixDefaultProjectRelayID = "UHJvamVjdDox"

const (
	phoenixSpanFilterLLM        = "span_kind == 'LLM'"
	phoenixSpanFilterDownstream = "attributes['polypus.downstream_model'] != ''"
)

const (
	graphStatusEmpty     = "empty"
	graphStatusLive      = "live"
	graphStatusLongTerm  = "long-term"
	graphStatusNotAChart = "not-a-chart"
)

const (
	concernPhoenixMetrics   = "phoenix-metrics"
	concernWork             = "work"
	concernBehaviorEngineer = "behavior-engineer"
	concernHome             = "home"
	concernApps             = "apps"
)

const (
	pathOpsGraphs = landing.HrefOpsGraphs
	pathEchartsJS = landing.EchartsPath
)

type graphPoint struct {
	X string  `json:"x"`
	Y float64 `json:"y"`
}

type graphSeries struct {
	Name   string       `json:"name"`
	Points []graphPoint `json:"points"`
}

type graphLink struct {
	Href  string `json:"href"`
	Label string `json:"label"`
}

type graphCard struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description,omitempty"`
	Concern     string        `json:"concern"`
	Status      string        `json:"status"`
	PollHref    string        `json:"poll_href,omitempty"`
	Message     string        `json:"message,omitempty"`
	Series      []graphSeries `json:"series,omitempty"`
	Links       []graphLink   `json:"links,omitempty"`
}

type phoenixLinkBase struct {
	UIBase    string
	ProjectID string
}

type graphsPayload struct {
	Cards []graphCard `json:"cards"`
}

type catalogRow struct {
	Title       string
	Concern     string
	Description string
}

// catalogRows is the union of graph row titles in docs/observability-graphs.md.
var catalogRows = []catalogRow{
	{Title: "Traces over time", Concern: concernPhoenixMetrics, Description: "Daily LLM hops counted in the gateway rollup, not Phoenix span volume."},
	{Title: "Trace latency percentiles", Concern: concernPhoenixMetrics, Description: "Daily p50, p90, and p99 milliseconds from Phoenix ingest (latency_p50_ms, latency_p90_ms, latency_p99_ms)."},
	{Title: "Cost in USD, top models by cost or tokens", Concern: concernPhoenixMetrics, Description: "Daily USD from Phoenix ingest (cost_usd_total) and top models in daily_model_cost. Live Phoenix Metrics still splits by downstream model."},
	{Title: "Token usage (prompt, completion)", Concern: concernPhoenixMetrics, Description: "Daily prompt and completion tokens in the gateway rollup. Cache and reasoning tokens are not stored."},
	{Title: "LLM errors over time", Concern: concernPhoenixMetrics, Description: "Daily hops recorded with a polypus.failure.layer value."},
	{Title: "Tool spans and tool span errors", Concern: concernPhoenixMetrics, Description: "Function and tool execution spans emitted by downstream client apps."},
	{Title: "Span, trace, session annotation scores", Concern: concernPhoenixMetrics, Description: "Human and automated evaluation scores recorded on traces in Phoenix."},
	{Title: "Cheap vs strong mix over time", Concern: concernWork, Description: "Daily hop counts on cheap, strong, and other downstream models (router efficient vs capable leaves)."},
	{Title: "Spend on a real trajectory", Concern: concernWork, Description: "Daily USD by downstream model from Phoenix topModelsByCost (daily_model_cost), not a single trace."},
	{Title: "Allowance remaining", Concern: concernWork, Description: "Estimated budget remaining against periodic organizational usage limits."},
	{Title: "Escalation or classifier fail-open", Concern: concernWork, Description: "Daily classifier fail-open events, not a rate."},
	{Title: "429 throttle vs 503 breaker", Concern: concernWork, Description: "HTTP 429 vs 503 is not in the gateway rollup. Failure layer counts are on Failures by layer over time."},
	{Title: "Breaker board", Concern: concernWork, Description: "Live operational status and failure rate for all upstream provider endpoints."},
	{Title: "Failures by layer over time", Concern: concernBehaviorEngineer, Description: "Daily error hops by polypus.failure.layer: cloudflare, polypus_breaker, switchyard, or leaf."},
	{Title: "Leaf hop latency (max, mean)", Concern: concernBehaviorEngineer, Description: "Daily max and mean milliseconds waiting on the leaf model."},
	{Title: "Interventions (reasoning merge, SSE drop)", Concern: concernBehaviorEngineer, Description: "Gateway interventions such as reasoning token merging or malformed SSE drops."},
	{Title: "Stream rewrite or drop rate", Concern: concernBehaviorEngineer, Description: "Frequency of real-time stream chunk rewrites or dropped usage blocks."},
	{Title: "CHAIN inventory noise vs LLM inference", Concern: concernBehaviorEngineer, Description: "Background client polling overhead compared to actual inference traffic."},
	{Title: "Failure dump", Concern: concernBehaviorEngineer, Description: "Durable debug snapshots recorded on disk for failed inference traces."},
	{Title: "One address reachable", Concern: concernHome, Description: "Liveness of the unified gateway endpoint on your Tailscale network."},
	{Title: "Backends up", Concern: concernHome, Description: "Health check probes across local and remote model provider backends."},
	{Title: "Home-lab spend", Concern: concernHome, Description: "Phoenix cost widgets for the project. The gateway rollup is gateway-wide tokens, not USD."},
	{Title: "Traffic per device or per app", Concern: concernHome, Description: "Request volume segmented by client application or registered device."},
	{Title: "Keys off devices", Concern: concernHome, Description: "Confirms provider credentials remain secured in the host OS keyring."},
	{Title: "End-to-end trace join", Concern: concernApps, Description: "Trace continuity when calling apps forward standard W3C traceparent headers."},
	{Title: "Client TOOL or AGENT next to gateway LLM", Concern: concernApps, Description: "Alignment of agent tool executions alongside gateway LLM spans."},
	{Title: "Client retries on 503 or 429", Concern: concernApps, Description: "Downstream app retry frequency following gateway or upstream rate limits."},
	{Title: "Time to first token", Concern: concernApps, Description: "Elapsed time before the first streaming response chunk reaches the caller."},
	{Title: "Batch jobs", Concern: concernApps, Description: "Batch completion job creation, status refreshes, and cancellation volume."},
	{Title: "Speech, embeddings, SystemOne volume", Concern: concernApps, Description: "Request traffic across audio, embedding, and decider API surfaces."},
}

// catalogTitles is derived from catalogRows for doc cross-check tests.
var catalogTitles = func() []string {
	out := make([]string, len(catalogRows))
	for i, row := range catalogRows {
		out[i] = row.Title
	}
	return out
}()

func (g *gatewayHandler) serveGraphs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		g.writeMethodNotAllowed(w, allowRead...)
		return
	}
	if g.rollup == nil {
		g.writeHandlerError(w, r, derrors.New(derrors.CodeNotReady, "gateway.serveGraphs", "rollup store missing"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	days, err := g.rollup.ListDays(ctx, 30)
	if err != nil {
		g.writeHandlerError(w, r, err)
		return
	}
	slices.Reverse(days)
	hasIngest, _ := g.rollup.HasIngestCursor(ctx)
	modelCosts, err := g.rollup.ListModelCosts(ctx, 30)
	if err != nil {
		g.writeHandlerError(w, r, err)
		return
	}
	cards := buildCatalogCards(days, modelCosts, newPhoenixLinkBase(r), hasIngest)
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		return
	}
	g.writeJSON(w, http.StatusOK, graphsPayload{Cards: cards})
}

func buildCatalogCards(days []rollup.DaySnapshot, modelCosts []rollup.ModelCostRow, phoenix phoenixLinkBase, hasIngestCursor bool) []graphCard {
	out := make([]graphCard, 0, len(catalogRows))
	for _, row := range catalogRows {
		out = append(out, cardForTitle(row.Title, row.Concern, row.Description, days, modelCosts, phoenix, hasIngestCursor))
	}
	return out
}

func newPhoenixLinkBase(r *http.Request) phoenixLinkBase {
	return phoenixLinkBase{
		UIBase:    landing.PhoenixUIBase(r),
		ProjectID: phoenixDefaultProjectRelayID,
	}
}

func (p phoenixLinkBase) href(path string, query url.Values) string {
	base := strings.TrimRight(p.UIBase, "/")
	if base == "" || p.ProjectID == "" {
		return ""
	}
	out := base + path
	if len(query) > 0 {
		out += "?" + query.Encode()
	}
	return out
}

func (p phoenixLinkBase) projectPath(tab string) string {
	return "/projects/" + url.PathEscape(p.ProjectID) + "/" + tab
}

func (p phoenixLinkBase) metrics() graphLink {
	q := url.Values{}
	q.Set("timeRangeKey", "7d")
	return graphLink{Href: p.href(p.projectPath("metrics"), q), Label: "Phoenix: top models by cost"}
}

func (p phoenixLinkBase) llmSpans() graphLink {
	q := url.Values{}
	q.Set("spanFilterCondition", phoenixSpanFilterLLM)
	q.Set("timeRangeKey", "7d")
	return graphLink{Href: p.href(p.projectPath("spans"), q), Label: "Phoenix: LLM spans"}
}

func (p phoenixLinkBase) downstreamSpans() graphLink {
	q := url.Values{}
	q.Set("spanFilterCondition", phoenixSpanFilterDownstream)
	q.Set("timeRangeKey", "7d")
	return graphLink{Href: p.href(p.projectPath("spans"), q), Label: "Phoenix: downstream model"}
}

func (p phoenixLinkBase) toolSpans() graphLink {
	q := url.Values{}
	q.Set("spanFilterCondition", "span_kind == 'TOOL'")
	q.Set("timeRangeKey", "7d")
	return graphLink{Href: p.href(p.projectPath("spans"), q), Label: "Phoenix: TOOL spans"}
}

func withLinks(c graphCard, links ...graphLink) graphCard {
	out := make([]graphLink, 0, len(links))
	for _, link := range links {
		if strings.TrimSpace(link.Href) == "" {
			continue
		}
		out = append(out, link)
	}
	c.Links = out
	return c
}

func cardForTitle(title, concern, desc string, days []rollup.DaySnapshot, modelCosts []rollup.ModelCostRow, phoenix phoenixLinkBase, hasIngestCursor bool) graphCard {
	id := strings.ToLower(strings.ReplaceAll(title, " ", "-"))
	id = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, id)
	setMeta := func(c graphCard) graphCard {
		c.Concern = concern
		c.Description = desc
		return c
	}
	switch title {
	case "Allowance remaining", "Traffic per device or per app":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "no-signal: nothing recorded in the gateway yet"})
	case "Keys off devices":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusNotAChart, Message: "Deploy and keyring setup success"})
	case "Tool spans and tool span errors":
		return withLinks(setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "tool", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.ToolSpanCount) })},
			graphSeries{Name: "tool_error", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.ToolErrorCount) })},
		)), phoenix.toolSpans())
	case "Client TOOL or AGENT next to gateway LLM":
		return withLinks(setMeta(graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Requires client-emit spans or app-side data"}), phoenix.toolSpans())
	case "Span, trace, session annotation scores":
		return withLinks(setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "annotation_mean", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return d.AnnotationScoreMean })},
		)), phoenix.metrics())
	case "End-to-end trace join",
		"Client retries on 503 or 429", "Time to first token":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Requires client-emit spans or app-side data"})
	case "Cost in USD, top models by cost or tokens":
		return withLinks(setMeta(ingestUSDCard(id, title, days, hasIngestCursor)),
			phoenix.metrics(), phoenix.downstreamSpans(), phoenix.llmSpans())
	case "Spend on a real trajectory":
		return withLinks(setMeta(ingestModelCostCard(id, title, days, modelCosts, hasIngestCursor)),
			phoenix.metrics(), phoenix.downstreamSpans())
	case "Home-lab spend":
		return withLinks(setMeta(ingestUSDCard(id, title, days, hasIngestCursor)),
			phoenix.metrics(), phoenix.downstreamSpans())
	case "429 throttle vs 503 breaker":
		return setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "http_429", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.HTTP429Count) })},
			graphSeries{Name: "http_503", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.HTTP503Count) })},
		))
	case "One address reachable":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health"})
	case "Backends up":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health/backends"})
	case "Breaker board":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health/upstreams"})
	case "Failure dump":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, Message: "GET /debug/failures/<trace_id>"})
	case "Trace latency percentiles":
		return withLinks(setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "p50_ms", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return d.LatencyP50Ms })},
			graphSeries{Name: "p90_ms", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return d.LatencyP90Ms })},
			graphSeries{Name: "p99_ms", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return d.LatencyP99Ms })},
		)), phoenix.metrics())
	case "Interventions (reasoning merge, SSE drop)":
		return setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "intervention", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.InterventionCount) })},
		))
	case "Stream rewrite or drop rate":
		return setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "stream_drop", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.StreamDropCount) })},
		))
	case "CHAIN inventory noise vs LLM inference":
		return setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "chain", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.ChainSpanCount) })},
			graphSeries{Name: "llm", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.LLMSpanCount) })},
		))
	case "Batch jobs":
		return setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "batch", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.BatchSpanCount) })},
		))
	case "Speech, embeddings, SystemOne volume":
		return setMeta(ingestSpanCard(id, title, days, hasIngestCursor,
			graphSeries{Name: "speech", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.SpeechSpanCount) })},
			graphSeries{Name: "transcription", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TranscriptionSpanCount) })},
			graphSeries{Name: "embeddings", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.EmbeddingsSpanCount) })},
			graphSeries{Name: apiFlavorSystemOne, Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.SystemOneSpanCount) })},
		))
	case "Cheap vs strong mix over time":
		return withLinks(setMeta(longTermCard(id, title, days,
			graphSeries{Name: "cheap", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.CheapCount) })},
			graphSeries{Name: "strong", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.StrongCount) })},
			graphSeries{Name: "other", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.OtherCount) })},
		)), phoenix.downstreamSpans(), phoenix.llmSpans())
	case "Token usage (prompt, completion)":
		return withLinks(setMeta(longTermCard(id, title, days,
			graphSeries{Name: "prompt", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TokenPrompt) })},
			graphSeries{Name: "completion", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TokenCompletion) })},
		)), phoenix.metrics(), phoenix.llmSpans())
	case "Escalation or classifier fail-open":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "fail_open", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailOpenTotal) })},
		))
	case "Failures by layer over time":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "cloudflare", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailCloudflare) })},
			graphSeries{Name: "polypus_breaker", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailPolypusBrk) })},
			graphSeries{Name: "switchyard", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailSwitchyard) })},
			graphSeries{Name: "leaf", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailLeaf) })},
		))
	case "Leaf hop latency (max, mean)":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "max_ms", Points: dayPoints(days, hopMaxMs)},
			graphSeries{Name: "mean_ms", Points: dayPoints(days, hopMeanMs)},
		))
	case "Traces over time":
		return withLinks(setMeta(longTermCard(id, title, days,
			graphSeries{Name: "traces", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TraceCount) })},
		)), phoenix.metrics())
	case "LLM errors over time":
		return withLinks(setMeta(longTermCard(id, title, days,
			graphSeries{Name: "llm_errors", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.LLMErrorCount) })},
		)), phoenix.metrics())
	default:
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "No rollup series for this row yet"})
	}
}

func hopMaxMs(d rollup.DaySnapshot) float64 {
	if d.HopCount == 0 {
		return 0
	}
	return float64(d.HopMaxMs)
}

func hopMeanMs(d rollup.DaySnapshot) float64 {
	if d.HopCount == 0 {
		return 0
	}
	return float64(d.HopSumMs) / float64(d.HopCount)
}

func ingestUSDCard(id, title string, days []rollup.DaySnapshot, hasIngestCursor bool) graphCard {
	series := []graphSeries{
		{Name: "usd", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return d.CostUSDTotal })},
	}
	if !hasIngestCursor && !rollupDaysHavePositive(days, func(d rollup.DaySnapshot) float64 { return d.CostUSDTotal }) {
		return graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Rollup stores no USD until Phoenix ingest runs (PHOENIX_BASE_URL)."}
	}
	return longTermCard(id, title, days, series...)
}

func ingestSpanCard(id, title string, days []rollup.DaySnapshot, hasIngestCursor bool, series ...graphSeries) graphCard {
	if !hasIngestCursor && !rollupSeriesHaveData(days, series) {
		return graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Rollup stores no daily series until Phoenix ingest runs (PHOENIX_BASE_URL)."}
	}
	return longTermCard(id, title, days, series...)
}

func ingestModelCostCard(id, title string, days []rollup.DaySnapshot, modelCosts []rollup.ModelCostRow, hasIngestCursor bool) graphCard {
	series := modelCostSeries(days, modelCosts)
	if !hasIngestCursor && !rollupSeriesHaveData(days, series) {
		return graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Rollup stores no model USD until Phoenix ingest runs (PHOENIX_BASE_URL)."}
	}
	return longTermCard(id, title, days, series...)
}

func modelCostSeries(days []rollup.DaySnapshot, rows []rollup.ModelCostRow) []graphSeries {
	if len(days) == 0 || len(rows) == 0 {
		return nil
	}
	type key struct{ day, model string }
	points := map[key]float64{}
	models := map[string]struct{}{}
	for _, row := range rows {
		if row.Model == "" {
			continue
		}
		models[row.Model] = struct{}{}
		points[key{day: row.Day, model: row.Model}] = row.Cost
	}
	names := make([]string, 0, len(models))
	for m := range models {
		names = append(names, m)
	}
	slices.Sort(names)
	if len(names) > 8 {
		names = names[:8]
	}
	out := make([]graphSeries, 0, len(names))
	for _, model := range names {
		pts := make([]graphPoint, 0, len(days))
		for _, d := range days {
			pts = append(pts, graphPoint{X: d.Day, Y: points[key{day: d.Day, model: model}]})
		}
		out = append(out, graphSeries{Name: model, Points: pts})
	}
	return out
}

func rollupDaysHavePositive(days []rollup.DaySnapshot, pick func(rollup.DaySnapshot) float64) bool {
	for _, d := range days {
		if pick(d) > 0 {
			return true
		}
	}
	return false
}

func rollupSeriesHaveData(_ []rollup.DaySnapshot, series []graphSeries) bool {
	for _, s := range series {
		for _, p := range s.Points {
			if p.Y > 0 {
				return true
			}
		}
	}
	return false
}

func longTermCard(id, title string, days []rollup.DaySnapshot, series ...graphSeries) graphCard {
	c := graphCard{ID: id, Title: title, Status: graphStatusLongTerm, Series: series}
	if len(days) == 0 {
		c.Message = "No daily rows yet; traffic fills SQLite over UTC days"
	}
	return c
}

func dayPoints(days []rollup.DaySnapshot, pick func(rollup.DaySnapshot) float64) []graphPoint {
	out := make([]graphPoint, 0, len(days))
	for _, d := range days {
		out = append(out, graphPoint{X: d.Day, Y: pick(d)})
	}
	return out
}

func (g *gatewayHandler) serveEchartsJS(w http.ResponseWriter, r *http.Request) {
	landing.ServeEchartsJS(w, r, g.log)
}
