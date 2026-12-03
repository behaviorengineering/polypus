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
	day := time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	store, err := rollup.Config{Path: path, Clock: func() time.Time { return day }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.RecordMix(rollup.MixCheap)
	store.Flush(context.Background())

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
	if len(payload.Cards) != len(catalogTitles) {
		t.Fatalf("cards %d want %d", len(payload.Cards), len(catalogTitles))
	}
	validConcerns := map[string]bool{
		concernPhoenixMetrics:   true,
		concernWork:             true,
		concernBehaviorEngineer: true,
		concernHome:             true,
		concernApps:             true,
	}
	foundMix := false
	for _, c := range payload.Cards {
		if c.Concern == "" || !validConcerns[c.Concern] {
			t.Fatalf("card %q missing or invalid concern %q", c.Title, c.Concern)
		}
		if c.Description == "" {
			t.Fatalf("card %q missing description", c.Title)
		}
		if c.Title == "Cheap vs strong mix over time" {
			foundMix = true
			if c.Concern != concernWork {
				t.Fatalf("mix concern %+v", c)
			}
			if c.Status != graphStatusLongTerm || len(c.Series) < 2 {
				t.Fatalf("mix card %+v", c)
			}
		}
		if c.Title == "Allowance remaining" && c.Status != graphStatusEmpty {
			t.Fatalf("allowance %+v", c)
		}
		if c.Title == "Keys off devices" && c.Status != graphStatusNotAChart {
			t.Fatalf("keys %+v", c)
		}
	}
	if !foundMix {
		t.Fatal("missing mix card")
	}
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
