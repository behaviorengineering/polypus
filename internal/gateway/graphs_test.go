package gateway

import (
	"context"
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
	if c.Status != graphStatusLongTerm || len(c.Series) < 2 {
		t.Fatalf("mix card %+v", c)
	}
	if len(c.Series[0].Points) != 7 || len(c.Series[1].Points) != 7 {
		t.Fatalf("mix series points %+v", c.Series)
	}
	if c.Series[0].Points[0].Y == 0 || c.Series[1].Points[0].Y == 0 {
		t.Fatalf("mix zero y %+v", c.Series)
	}
	return true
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
