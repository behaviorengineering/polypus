package phoenix

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCostSummary(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"node":{"costSummary":{"total":{"cost":3.5,"tokens":1000}},"topModelsByCost":{"edges":[]}}}}`))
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
		_, _ = w.Write([]byte(`{"data":{"node":{"costSummary":{"total":{"cost":1}},"topModelsByCost":{"edges":[{"node":{"name":"gpt-6-luna","costSummary":{"total":{"cost":0.8,"tokens":400}}}}]}}}}`))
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
