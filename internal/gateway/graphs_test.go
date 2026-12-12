package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/rollup"
)

func TestGraphsJSONListsCatalogCards(t *testing.T) {
	payload := decodeGraphsPayload(t, seededGraphsStore(t))
	if len(payload.Cards) != len(catalogTitles) {
		t.Fatalf("cards %d want %d", len(payload.Cards), len(catalogTitles))
	}
	if !assertGraphsCatalogCards(t, payload.Cards) {
		t.Fatal("missing mix card")
	}
}

func seededGraphsStore(t *testing.T) *rollup.Store {
	t.Helper()
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	if err := (rollup.SeedConfig{Path: path, Days: 7, Start: start}).Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	store, err := rollup.Config{Path: path, Clock: func() time.Time { return start.AddDate(0, 0, 6) }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func decodeGraphsPayload(t *testing.T, store *rollup.Store) graphsPayload {
	t.Helper()
	g := &gatewayHandler{rollup: store}
	req := httptest.NewRequest(http.MethodGet, pathOpsGraphs, nil)
	req.Host = "polypus.test:1320"
	rec := httptest.NewRecorder()
	g.serveGraphs(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var payload graphsPayload
	if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func assertGraphsCatalogCards(t *testing.T, cards []graphCard) (foundMix bool) {
	t.Helper()
	validConcerns := map[string]bool{
		concernPhoenixMetrics:   true,
		concernWork:             true,
		concernBehaviorEngineer: true,
		concernHome:             true,
		concernApps:             true,
	}
	for _, c := range cards {
		if c.Concern == "" || !validConcerns[c.Concern] {
			t.Fatalf("card %q missing or invalid concern %q", c.Title, c.Concern)
		}
		if c.Description == "" {
			t.Fatalf("card %q missing description", c.Title)
		}
		switch c.Title {
		case "Cheap vs strong mix over time":
			foundMix = assertMixGraphCard(t, c)
		case "Allowance remaining":
			if c.Status != graphStatusEmpty {
				t.Fatalf("allowance %+v", c)
			}
		case "Keys off devices":
			if c.Status != graphStatusNotAChart {
				t.Fatalf("keys %+v", c)
			}
		}
	}
	return foundMix
}

func assertMixGraphCard(t *testing.T, c graphCard) bool {
	t.Helper()
	if c.Concern != concernWork {
		t.Fatalf("mix concern %+v", c)
	}
	if c.Status != graphStatusLongTerm || len(c.Series) != 3 {
		t.Fatalf("mix card %+v", c)
	}
	if c.Series[0].Name != "cheap" || c.Series[1].Name != "strong" || c.Series[2].Name != "other" {
		t.Fatalf("mix series names %+v", c.Series)
	}
	if len(c.Series[0].Points) != 7 || len(c.Series[1].Points) != 7 {
		t.Fatalf("mix series points %+v", c.Series)
	}
	if c.Series[0].Points[0].Y == 0 || c.Series[1].Points[0].Y == 0 {
		t.Fatalf("mix zero y %+v", c.Series)
	}
	return true
}

func TestGraphsSeriesMatchCardTitles(t *testing.T) {
	payload := decodeGraphsPayload(t, seededGraphsStore(t))
	byTitle := make(map[string]graphCard, len(payload.Cards))
	seen := make(map[string]string)
	for _, c := range payload.Cards {
		byTitle[c.Title] = c
		if c.Status != graphStatusLongTerm {
			continue
		}
		key := seriesNamesKey(c.Series)
		if other, ok := seen[key]; ok {
			t.Fatalf("cards %q and %q share series %s", other, c.Title, key)
		}
		seen[key] = c.Title
	}

	assertNamedSeries(t, byTitle, "Traces over time", "traces")
	assertNamedSeries(t, byTitle, "Token usage (prompt, completion)", "prompt", "completion")
	assertNamedSeries(t, byTitle, "LLM errors over time", "llm_errors")
	assertNamedSeries(t, byTitle, "Cheap vs strong mix over time", "cheap", "strong", "other")
	assertNamedSeries(t, byTitle, "Escalation or classifier fail-open", "fail_open")
	assertNamedSeries(t, byTitle, "Failures by layer over time", "cloudflare", "polypus_breaker", "switchyard", "leaf")
	assertNamedSeries(t, byTitle, "Leaf hop latency (max, mean)", "max_ms", "mean_ms")

	for _, title := range []string{
		"Cost in USD, top models by cost or tokens",
		"Spend on a real trajectory",
		"Home-lab spend",
		"429 throttle vs 503 breaker",
		"Trace latency percentiles",
	} {
		c, ok := byTitle[title]
		if !ok {
			t.Fatalf("missing card %q", title)
		}
		if c.Status != graphStatusEmpty {
			t.Fatalf("%s status %q want empty %+v", title, c.Status, c)
		}
		if len(c.Series) != 0 {
			t.Fatalf("%s still plots %+v", title, c.Series)
		}
	}

	cost := byTitle["Cost in USD, top models by cost or tokens"]
	assertPhoenixQueryLinks(t, cost, "/metrics", "spanFilterCondition")
	spend := byTitle["Spend on a real trajectory"]
	assertPhoenixQueryLinks(t, spend, "/metrics", "polypus.downstream_model")
}

func assertPhoenixQueryLinks(t *testing.T, c graphCard, needles ...string) {
	t.Helper()
	if len(c.Links) == 0 {
		t.Fatalf("%s missing Phoenix links %+v", c.Title, c)
	}
	joined := ""
	for _, link := range c.Links {
		if !strings.Contains(link.Href, "://polypus.test:6006/projects/"+phoenixDefaultProjectRelayID+"/") {
			t.Fatalf("%s href %q", c.Title, link.Href)
		}
		joined += link.Href + " "
	}
	for _, needle := range needles {
		if !strings.Contains(joined, needle) {
			t.Fatalf("%s links %q missing %q", c.Title, joined, needle)
		}
	}
}

func TestPhoenixDefaultProjectRelayID(t *testing.T) {
	t.Parallel()
	got := base64.StdEncoding.EncodeToString([]byte("Project:1"))
	if got != phoenixDefaultProjectRelayID {
		t.Fatalf("relay id %q want %q", phoenixDefaultProjectRelayID, got)
	}
}

func assertNamedSeries(t *testing.T, byTitle map[string]graphCard, title string, names ...string) {
	t.Helper()
	c, ok := byTitle[title]
	if !ok {
		t.Fatalf("missing card %q", title)
	}
	if c.Status != graphStatusLongTerm {
		t.Fatalf("%s status %q want long-term", title, c.Status)
	}
	if len(c.Series) != len(names) {
		t.Fatalf("%s series %+v want %v", title, c.Series, names)
	}
	for i, name := range names {
		if c.Series[i].Name != name {
			t.Fatalf("%s series[%d]=%q want %q", title, i, c.Series[i].Name, name)
		}
		if len(c.Series[i].Points) == 0 {
			t.Fatalf("%s series %q has no points", title, name)
		}
	}
}

func seriesNamesKey(series []graphSeries) string {
	names := make([]string, len(series))
	for i, s := range series {
		names[i] = s.Name
	}
	return strings.Join(names, ",")
}

func TestCostCardUsesRollup(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	if err := (rollup.SeedConfig{Path: path, Days: 3, Start: start}).Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	store, err := rollup.Config{Path: path, Clock: func() time.Time { return start.AddDate(0, 0, 2) }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := store.SetCostUSD(ctx, "2026-03-03", 12.5); err != nil {
		t.Fatal(err)
	}
	if err := store.SetIngestCursor(ctx, rollup.IngestCursor{Source: rollup.IngestSourcePhoenix, LastEnd: "t", LastOK: "t"}); err != nil {
		t.Fatal(err)
	}
	payload := decodeGraphsPayload(t, store)
	byTitle := map[string]graphCard{}
	for _, c := range payload.Cards {
		byTitle[c.Title] = c
	}
	assertNamedSeries(t, byTitle, "Cost in USD, top models by cost or tokens", "usd")
}

func TestCatalogTitlesMatchObservabilityDoc(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "observability-graphs.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, title := range catalogTitles {
		if !strings.Contains(doc, "| "+title+" |") {
			t.Errorf("catalog title missing from docs/observability-graphs.md: %s", title)
		}
	}
}
