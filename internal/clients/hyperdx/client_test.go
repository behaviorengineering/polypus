package hyperdx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestCreateClientRequiresURLAndHTTP(t *testing.T) {
	t.Parallel()
	_, err := (Config{}).CreateClient()
	if derrors.CodeOf(err) != derrors.CodeInvalid {
		t.Fatalf("got %v", err)
	}
}

func TestCountPolypusChat(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/sources", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]source{{ID: "src1", Kind: "trace", Name: "otel_traces"}})
	})
	mux.HandleFunc("/api/v2/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode([]map[string]string{{"TraceId": "abc"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	n, err := c.Count(testCtx(t), start, end, "SpanName LIKE '%polypus.chat%'")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("count %d want 1", n)
	}
}

func TestCount401WithoutKey(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Count(testCtx(t), time.Now().UTC(), time.Now().UTC(), "1=1")
	if derrors.CodeOf(err) != derrors.CodeUnavailable {
		t.Fatalf("got %v", err)
	}
}
