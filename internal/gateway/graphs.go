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
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Status   string        `json:"status"`
	PollHref string        `json:"poll_href,omitempty"`
	Message  string        `json:"message,omitempty"`
	Series   []graphSeries `json:"series,omitempty"`
}

type graphsPayload struct {
	Cards []graphCard `json:"cards"`
}

// catalogTitles is the union of graph row titles in docs/observability-graphs.md.
var catalogTitles = []string{
	"Traces over time",
	"Trace latency percentiles",
	"Cost in USD, top models by cost or tokens",
	"Token usage (prompt, completion, cache, reasoning)",
	"LLM span counts and LLM errors over time",
	"Tool spans and tool span errors",
	"Span, trace, session annotation scores",
	"Cheap vs strong mix over time",
	"Spend on a real trajectory",
	"Allowance remaining",
	"Escalation or classifier fail-open",
	"429 throttle vs 503 breaker",
	"Breaker board",
	"Failures by layer over time",
	"Hop latency of the leaf",
	"Interventions (reasoning merge, SSE drop)",
	"Stream rewrite or drop rate",
	"CHAIN inventory noise vs LLM inference",
	"Failure dump",
	"One address reachable",
	"Backends up",
	"Home-lab spend",
	"Traffic per device or per app",
	"Keys off devices",
	"End-to-end trace join",
	"Client TOOL or AGENT next to gateway LLM",
	"Client retries on 503 or 429",
	"Time to first token",
	"Batch jobs",
	"Speech, embeddings, SystemOne volume",
}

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
	out := make([]graphCard, 0, len(catalogTitles))
	for _, title := range catalogTitles {
		out = append(out, cardForTitle(title, days))
	}
	return out
}

func cardForTitle(title string, days []rollup.DaySnapshot) graphCard {
	id := strings.ToLower(strings.ReplaceAll(title, " ", "-"))
	id = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, id)
	switch title {
	case "Allowance remaining", "Traffic per device or per app":
		return graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "no-signal: nothing recorded in the gateway yet"}
	case "Keys off devices":
		return graphCard{ID: id, Title: title, Status: graphStatusNotAChart, Message: "Deploy and keyring setup success"}
	case "Tool spans and tool span errors", "Span, trace, session annotation scores",
		"End-to-end trace join", "Client TOOL or AGENT next to gateway LLM",
		"Client retries on 503 or 429", "Time to first token":
		return graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Requires client-emit spans or app-side data"}
	case "One address reachable":
		return graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health"}
	case "Backends up":
		return graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health/backends"}
	case "Breaker board":
		return graphCard{ID: id, Title: title, Status: graphStatusLive, PollHref: "/health/upstreams"}
	case "Failure dump":
		return graphCard{ID: id, Title: title, Status: graphStatusLive, Message: "GET /debug/failures/<trace_id>"}
	case "Interventions (reasoning merge, SSE drop)", "Stream rewrite or drop rate",
		"CHAIN inventory noise vs LLM inference", "Batch jobs", "Speech, embeddings, SystemOne volume",
		"Trace latency percentiles":
		return graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "Live trace window only (Phoenix/HyperDX)"}
	case "Cheap vs strong mix over time":
		return longTermCard(id, title, days,
			graphSeries{Name: "cheap", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.CheapCount) })},
			graphSeries{Name: "strong", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.StrongCount) })},
		)
	case "Spend on a real trajectory", "Home-lab spend", "Token usage (prompt, completion, cache, reasoning)":
		return longTermCard(id, title, days,
			graphSeries{Name: "tokens", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TokenTotal) })},
		)
	case "Escalation or classifier fail-open":
		return longTermCard(id, title, days,
			graphSeries{Name: "fail_open", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailOpenTotal) })},
		)
	case "Failures by layer over time", "429 throttle vs 503 breaker":
		return longTermCard(id, title, days,
			graphSeries{Name: "cloudflare", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailCloudflare) })},
			graphSeries{Name: "polypus_breaker", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailPolypusBrk) })},
			graphSeries{Name: "switchyard", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailSwitchyard) })},
			graphSeries{Name: "leaf", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.FailLeaf) })},
		)
	case "Hop latency of the leaf":
		return longTermCard(id, title, days,
			graphSeries{Name: "max_ms", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 {
				if d.HopCount == 0 {
					return 0
				}
				return float64(d.HopMaxMs)
			})},
		)
	case "Traces over time", "LLM span counts and LLM errors over time":
		return longTermCard(id, title, days,
			graphSeries{Name: "traces", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TraceCount) })},
			graphSeries{Name: "llm_errors", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.LLMErrorCount) })},
		)
	case "Cost in USD, top models by cost or tokens":
		return longTermCard(id, title, days,
			graphSeries{Name: "tokens", Points: dayPoints(days, func(d rollup.DaySnapshot) float64 { return float64(d.TokenTotal) })},
		)
	default:
		return graphCard{ID: id, Title: title, Status: graphStatusEmpty, Message: "No rollup series for this row yet"}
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
