package phoenix

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDayMetricsDecodesQuantilesAndCounts(t *testing.T) {
	t.Parallel()
	fixture := `{"data":{"node":{"p50":18.0,"p90":2257.4,"p99":30300.1,"clientGet":168,"chat":427,"router":1,"batch":0,"speech":0,"transcription":0,"embeddings":0,"systemone":246,"tool":0,"toolError":0,"intervention":0,"streamDrop":0,"http429":0,"http503":0,"spanAnnotationNames":[]}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(fixture))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.DayMetrics(testCtx(t), DefaultProjectRelayID, TimeRange{Start: "2026-01-01T00:00:00Z", End: "2026-01-02T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if got.LatencyP50Ms != 18 || got.LatencyP90Ms != 2257.4 {
		t.Fatalf("latency %+v", got)
	}
	if got.ChainInventory != 168 || got.LLMSpans != 428 || got.SystemOne != 246 {
		t.Fatalf("counts %+v", got)
	}
}

func TestRecordCountUsesFilterVariable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"node":{"recordCount":1774}}}`))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.RecordCount(testCtx(t), DefaultProjectRelayID, TimeRange{Start: "a", End: "b"}, FilterSpanKindTOOL)
	if err != nil {
		t.Fatal(err)
	}
	if got != 1774 {
		t.Fatalf("got %d", got)
	}
}

func TestDayMetricsGraphQLError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"errors":[{"message":"invalid syntax"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err = c.DayMetrics(ctx, DefaultProjectRelayID, TimeRange{})
	if err == nil {
		t.Fatal("expected graphql error")
	}
}
