package switchyardmetrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/outbound"
)

func TestFetchReturnsBody(t *testing.T) {
	t.Parallel()
	const body = "switchyard_classifier_fail_open_total 3\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := Config{
		MetricsURL: srv.URL,
		HTTPClient: srv.Client(),
		Policies:   outbound.NewPoliciesWith(outbound.Backoff{Min: time.Millisecond, Max: 2 * time.Millisecond}),
	}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	got, err := c.Fetch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Fatalf("got %q", got)
	}
}
