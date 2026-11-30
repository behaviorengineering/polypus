package phoenix

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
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
		t.Fatalf("want invalid url, got %v", err)
	}
	_, err = (Config{BaseURL: "http://127.0.0.1:6006"}).CreateClient()
	if derrors.CodeOf(err) != derrors.CodeInvalid {
		t.Fatalf("want invalid http, got %v", err)
	}
}

func TestListCustomModelsStopsAtBuiltIn(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var listN int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(body, &req)
		if !strings.Contains(req.Query, "generativeModels") {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		mu.Lock()
		listN++
		n := listN
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"edges":[{"node":{"id":"c1","provider":"openrouter","namePattern":"^google/gemini-3-flash-preview$","kind":"CUSTOM","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":0.5}]}}]}}}`))
		case 2:
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"edges":[{"node":{"id":"b1","provider":null,"namePattern":"^gpt-4o$","kind":"BUILT_IN","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":2.5}]}}]}}}`))
		default:
			t.Errorf("list page %d, want stop after built-in", n)
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[]}}}`))
		}
	}))
	t.Cleanup(srv.Close)

	c, err := (Config{BaseURL: srv.URL, HTTP: srv.Client()}).CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.ListCustomModels(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if listN != 2 {
		t.Fatalf("list pages=%d, want 2", listN)
	}
	if len(rows) != 1 || rows[0].ID != "c1" {
		t.Fatalf("rows %+v, want the custom page only", rows)
	}
}

func TestGraphQLRetriesHTTP503(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		n := hits
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("starting"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[]}}}`))
	}))
	t.Cleanup(srv.Close)

	c, err := (Config{
		BaseURL:  srv.URL,
		HTTP:     srv.Client(),
		Policies: outbound.NewPoliciesWith(outbound.Backoff{Min: time.Millisecond, Max: 2 * time.Millisecond}),
	}).CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.ListCustomModels(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows %+v", rows)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits < 2 {
		t.Fatalf("hits=%d, want retry after 503", hits)
	}
}

func TestGraphQLBodyError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"errors":[{"message":"busy"}]}`))
	}))
	t.Cleanup(srv.Close)
	c, err := (Config{BaseURL: srv.URL, HTTP: srv.Client()}).CreateClient()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.ListCustomModels(testCtx(t))
	if derrors.CodeOf(err) != derrors.CodeInvalid {
		t.Fatalf("want invalid graphql, got %v", err)
	}
}
