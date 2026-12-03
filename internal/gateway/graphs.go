package gateway

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/gateway/landing"
	"github.com/behaviorengineering/polypus/internal/rollup"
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

type graphCard struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description,omitempty"`
	Concern     string        `json:"concern"`
	Status      string        `json:"status"`
	PollHref    string        `json:"poll_href,omitempty"`
	Message     string        `json:"message,omitempty"`
	Series      []graphSeries `json:"series,omitempty"`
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
	{Title: "Traces over time", Concern: concernPhoenixMetrics, Description: "Total inference traces and spans captured across all applications."},
	{Title: "Trace latency percentiles", Concern: concernPhoenixMetrics, Description: "p50, p90, and p99 response times for requests hitting the gateway."},
	{Title: "Cost in USD, top models by cost or tokens", Concern: concernPhoenixMetrics, Description: "Estimated cost breakdown by downstream model based on token counts."},
	{Title: "Token usage (prompt, completion, cache, reasoning)", Concern: concernPhoenixMetrics, Description: "Volume of prompt, completion, cache, and reasoning tokens processed."},
	{Title: "LLM span counts and LLM errors over time", Concern: concernPhoenixMetrics, Description: "Count of model invocations and error responses across chat and routing."},
	{Title: "Tool spans and tool span errors", Concern: concernPhoenixMetrics, Description: "Function and tool execution spans emitted by downstream client apps."},
	{Title: "Span, trace, session annotation scores", Concern: concernPhoenixMetrics, Description: "Human and automated evaluation scores recorded on traces in Phoenix."},
	{Title: "Cheap vs strong mix over time", Concern: concernWork, Description: "Ratio of easy turns on cheap models versus hard turns escalated to strong models."},
	{Title: "Spend on a real trajectory", Concern: concernWork, Description: "Actual token and USD cost accumulated during multi-turn agent runs."},
	{Title: "Allowance remaining", Concern: concernWork, Description: "Estimated budget remaining against periodic organizational usage limits."},
	{Title: "Escalation or classifier fail-open", Concern: concernWork, Description: "Rate at which routing classifiers fail open or latch onto strong models."},
	{Title: "429 throttle vs 503 breaker", Concern: concernWork, Description: "Provider rate limits versus proactive gateway circuit breaker trips."},
	{Title: "Breaker board", Concern: concernWork, Description: "Live operational status and failure rate for all upstream provider endpoints."},
	{Title: "Failures by layer over time", Concern: concernBehaviorEngineer, Description: "Where errors occurred: cloudflare, breaker, switchyard, or leaf models."},
	{Title: "Hop latency of the leaf", Concern: concernBehaviorEngineer, Description: "Time spent waiting on the final provider model to generate tokens."},
	{Title: "Interventions (reasoning merge, SSE drop)", Concern: concernBehaviorEngineer, Description: "Gateway interventions such as reasoning token merging or malformed SSE drops."},
	{Title: "Stream rewrite or drop rate", Concern: concernBehaviorEngineer, Description: "Frequency of real-time stream chunk rewrites or dropped usage blocks."},
	{Title: "CHAIN inventory noise vs LLM inference", Concern: concernBehaviorEngineer, Description: "Background client polling overhead compared to actual inference traffic."},
	{Title: "Failure dump", Concern: concernBehaviorEngineer, Description: "Durable debug snapshots recorded on disk for failed inference traces."},
	{Title: "One address reachable", Concern: concernHome, Description: "Liveness of the unified gateway endpoint on your Tailscale network."},
	{Title: "Backends up", Concern: concernHome, Description: "Health check probes across local and remote model provider backends."},
	{Title: "Home-lab spend", Concern: concernHome, Description: "Combined model usage cost across all personal devices and automations."},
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
	cards := buildCatalogCards(days)
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		return
	}
	g.writeJSON(w, http.StatusOK, graphsPayload{Cards: cards})
}

func buildCatalogCards(days []rollup.DaySnapshot) []graphCard {
	out := make([]graphCard, 0, len(catalogRows))
	for _, row := range catalogRows {
		out = append(out, cardForTitle(row.Title, row.Concern, row.Description, days))
	}
	return out
}

func cardForTitle(title, concern, desc string, days []rollup.DaySnapshot) graphCard {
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
	case "Tool spans and tool span errors", "Span, trace, session annotation scores",
		"End-to-end trace join", "Client TOOL or AGENT next to gateway LLM",
		"Client retries on 503 or 429", "Time to first token":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Requires client-emit spans or app-side data"})
	case "One address reachable":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health"})
	case "Backends up":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health/backends"})
	case "Breaker board":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health/upstreams"})
	case "Failure dump":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusLive, Message: "GET /debug/failures/<trace_id>"})
	case "Interventions (reasoning merge, SSE drop)", "Stream rewrite or drop rate",
		"CHAIN inventory noise vs LLM inference", "Batch jobs", "Speech, embeddings, SystemOne volume",
		"Trace latency percentiles":
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Live trace window only (Phoenix/HyperDX)"})
	case "Cheap vs strong mix over time":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "cheap", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.CheapCount) })},
			graphSeries{Name: "strong", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.StrongCount) })},
		))
	case "Spend on a real trajectory", "Home-lab spend", "Token usage (prompt, completion, cache, reasoning)":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "tokens", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TokenTotal) })},
		))
	case "Escalation or classifier fail-open":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "fail_open", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailOpenTotal) })},
		))
	case "Failures by layer over time", "429 throttle vs 503 breaker":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "cloudflare", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailCloudflare) })},
			graphSeries{Name: "polypus_breaker", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailPolypusBrk) })},
			graphSeries{Name: "switchyard", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailSwitchyard) })},
			graphSeries{Name: "leaf", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailLeaf) })},
		))
	case "Hop latency of the leaf":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "max_ms", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 {
				if d.HopCount == 0 {
					return 0
				}
				return float64(d.HopMaxMs)
			})},
		))
	case "Traces over time", "LLM span counts and LLM errors over time":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "traces", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TraceCount) })},
			graphSeries{Name: "llm_errors", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.LLMErrorCount) })},
		))
	case "Cost in USD, top models by cost or tokens":
		return setMeta(longTermCard(id, title, days,
			graphSeries{Name: "tokens", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TokenTotal) })},
		))
	default:
		return setMeta(graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "No rollup series for this row yet"})
	}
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
