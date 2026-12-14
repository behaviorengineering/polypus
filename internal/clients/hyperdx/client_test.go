package hyperdx

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestCountFallsBackToClickhouseProxy(t *testing.T) {
	t.Parallel()
	const connID = "6ab8fb70b7d54ef9550f6e34"
	var gotSQL string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/sources", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/api/v2/search", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/api/sources", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]source{{HID: "trace-src", Kind: "trace", Name: "Traces"}})
	})
	mux.HandleFunc("/api/connections", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]source{{HID: connID, Name: "Local ClickHouse"}})
	})
	mux.HandleFunc("/api/clickhouse-proxy", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method %s", r.Method)
		}
		if r.Header.Get("x-hyperdx-connection-id") != connID {
			http.Error(w, "missing connection", http.StatusBadRequest)
			return
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		gotSQL = string(b)
		_, _ = w.Write([]byte("42\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	n, err := c.Count(testCtx(t), start, end, "openinference_span_kind = 'TOOL' AND StatusCode = 'ERROR'")
	if err != nil {
		t.Fatal(err)
	}
	if n != 42 {
		t.Fatalf("count %d want 42", n)
	}
	if !strings.Contains(gotSQL, "SpanAttributes['openinference.span.kind']") {
		t.Fatalf("sql missing SpanAttributes rewrite: %s", gotSQL)
	}
	if !strings.Contains(gotSQL, "upperUTF8(StatusCode) = 'ERROR'") {
		t.Fatalf("sql missing StatusCode rewrite: %s", gotSQL)
	}
	if !strings.Contains(gotSQL, "parseDateTime64BestEffort('2026-12-14 02:00:00.000000000', 9, 'UTC')") {
		t.Fatalf("sql missing start bound: %s", gotSQL)
	}
	if strings.Contains(gotSQL, "openinference_span_kind") {
		t.Fatalf("sql still has HyperDX alias: %s", gotSQL)
	}
}

func TestCountClickhouseUnsafeWhere(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/sources", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]source{{HID: "trace-src", Kind: "trace", Name: "Traces"}})
	})
	mux.HandleFunc("/api/v2/search", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/api/clickhouse-proxy", func(http.ResponseWriter, *http.Request) {
		t.Fatal("proxy must not run for unsafe where")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Count(testCtx(t), time.Now().UTC(), time.Now().UTC().Add(time.Minute), "1=1; DROP TABLE otel_traces")
	if derrors.CodeOf(err) != derrors.CodeInvalid && derrors.CodeOf(err) != derrors.CodeUnavailable {
		t.Fatalf("got %v", err)
	}
	if err == nil || !strings.Contains(err.Error(), "unsafe where") {
		t.Fatalf("want unsafe where, got %v", err)
	}
}

func TestCountSearchMissingWithoutProxy(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/sources", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]source{{HID: "trace-src", Kind: "trace", Name: "Traces"}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := Config{BaseURL: srv.URL, HTTP: srv.Client()}.CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Count(testCtx(t), time.Now().UTC(), time.Now().UTC().Add(time.Minute), "SpanName LIKE '%polypus.chat%'")
	if err == nil {
		t.Fatal("expected error")
	}
	if derrors.CodeOf(err) != derrors.CodeUnavailable {
		t.Fatalf("got %v", err)
	}
}
