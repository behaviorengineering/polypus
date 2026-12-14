package phoenix

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestProjectCostQueryPhoenix23Shape(t *testing.T) {
	t.Parallel()
	if strings.Contains(projectCostQuery, "first:") {
		t.Fatal("Phoenix 23 topModelsByCost rejects first")
	}
	if strings.Contains(projectCostQuery, "edges") {
		t.Fatal("Phoenix 23 topModelsByCost is a list, not a connection")
	}
}

func TestCostSummary(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"node":{"costSummary":{"total":{"cost":3.5,"tokens":1000}},"topModelsByCost":[]}}}`))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.CostSummary(testCtx(t), DefaultProjectRelayID, TimeRange{Start: "2026-01-01T00:00:00Z", End: "2026-01-02T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if got != 3.5 {
		t.Fatalf("cost %v want 3.5", got)
	}
}

func TestTopModelsByCost(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"node":{"costSummary":{"total":{"cost":1}},"topModelsByCost":[{"name":"gpt-6-luna","costSummary":{"total":{"cost":0.8,"tokens":400.0}}}]}}}`))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.TopModelsByCost(testCtx(t), DefaultProjectRelayID, TimeRange{Start: "a", End: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "gpt-6-luna" || got[0].Cost != 0.8 {
		t.Fatalf("got %+v", got)
	}
}

func TestCostSummaryHTTP500(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errors":[{"message":"boom"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err = c.CostSummary(ctx, DefaultProjectRelayID, TimeRange{})
	if err == nil {
		t.Fatal("expected error on http 500")
	}
}

func TestCostSummaryHTMLRejected(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><body>login</body></html>`))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CostSummary(testCtx(t), DefaultProjectRelayID, TimeRange{})
	if err == nil {
		t.Fatal("expected error for html body")
	}
}

func TestTopModelsByCostCapsAt25(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`{"data":{"node":{"costSummary":{"total":{"cost":1}},"topModelsByCost":[`)
	for i := 0; i < 30; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"name":"m","costSummary":{"total":{"cost":1,"tokens":1}}}`)
	}
	b.WriteString(`]}}}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(b.String()))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.TopModelsByCost(testCtx(t), DefaultProjectRelayID, TimeRange{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != maxTopModelsByCost {
		t.Fatalf("len %d want %d", len(got), maxTopModelsByCost)
	}
}

func TestLivePhoenixProjectCost(t *testing.T) {
	base := strings.TrimSpace(os.Getenv("PHOENIX_BASE_URL"))
	if base == "" {
		t.Skip("PHOENIX_BASE_URL unset")
	}
	c, err := Config{BaseURL: base, HTTP: http.DefaultClient}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	var lastErr error
	for i := 0; i < 2; i++ {
		tr, err := UTCDayTimeRange(now.AddDate(0, 0, -i).Format("2006-01-02"))
		if err != nil {
			t.Fatal(err)
		}
		cost, err := c.CostSummary(testCtx(t), DefaultProjectRelayID, tr)
		if err != nil {
			lastErr = err
			continue
		}
		models, err := c.TopModelsByCost(testCtx(t), DefaultProjectRelayID, tr)
		if err != nil {
			lastErr = err
			continue
		}
		if cost > 0 || len(models) > 0 {
			return
		}
	}
	if lastErr != nil {
		t.Fatal(lastErr)
	}
	t.Fatal("phoenix returned no cost for today or yesterday")
}
