package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/openaicompat"
	"github.com/behaviorengineering/polypus/internal/config"
	"github.com/behaviorengineering/polypus/internal/gateway/router"
	"github.com/behaviorengineering/polypus/internal/gateway/upstream"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

type recordingHostPriceSync struct {
	calls []string
}

func (r *recordingHostPriceSync) ApplyList(_ context.Context, backendID, _ string, allow []string, _ []byte) error {
	for _, a := range allow {
		r.calls = append(r.calls, backendID+":"+a)
	}
	return nil
}

func TestListReadDoesNotApplyHostPrices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{
				"id":       "google/gemma-4-26B-A4B-it",
				"metadata": map[string]any{"pricing": map[string]any{"input_tokens": 0.07, "output_tokens": 0.34}},
			}},
		})
	}))
	t.Cleanup(srv.Close)

	cfg := config.RouterConfig{
		Backends: map[string]config.BackendDef{
			"deepinfra": {
				ID:      "deepinfra",
				BaseURL: srv.URL,
				Remote:  false,
				Models: &config.BackendModels{
					AllowConfigured: true,
					Allow:           []string{"google/gemma-4-26B-A4B-it"},
				},
			},
		},
	}
	reg, err := router.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordingHostPriceSync{}
	policies := outbound.NewPolicies()
	h := modelsHandler{
		responder: testResponder,
		registry:  reg,
		compat:    openaicompat.Client{HTTP: srv.Client(), Policies: policies},
		priceSync: rec,
		upstreams: upstream.NewBoard(),
		cache:     newModelsInventoryCache(testResponder.log, time.Hour, func() time.Time { return time.Unix(1, 0) }),
		syncLife:  context.Background(),
	}
	b, ok := reg.Backend("deepinfra")
	if !ok {
		t.Fatal("backend")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	models, err := h.fetchBackendModelsAtURL(ctx, "", b, srv.URL+"/v1/models", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 0 {
		t.Fatalf("list read applied prices: %v", rec.calls)
	}
	if len(models) != 1 || models[0].Pricing == nil {
		t.Fatalf("pricing %+v", models)
	}
	if models[0].Pricing.Prompt != 0.07 || models[0].Pricing.Completion != 0.34 {
		t.Fatalf("prompt/completion %+v", models[0].Pricing)
	}
	h.applyHostPricesForBackend(b, allowedDownstreamModels(b))
	if len(rec.calls) != 1 || rec.calls[0] != "deepinfra:google/gemma-4-26B-A4B-it" {
		t.Fatalf("calls=%v", rec.calls)
	}
}

func TestPriceSyncSkipsGeminiBackend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "gemma"}}})
	}))
	t.Cleanup(srv.Close)
	rec := &recordingHostPriceSync{}
	policies := outbound.NewPolicies()
	cfg := config.RouterConfig{
		Backends: map[string]config.BackendDef{
			"gemini_paid": {ID: "gemini_paid", BaseURL: srv.URL, Remote: false, Models: &config.BackendModels{AllowConfigured: true, Allow: []string{"gemma"}}},
		},
	}
	reg, err := router.NewRegistry(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := modelsHandler{
		responder: testResponder,
		registry:  reg,
		compat:    openaicompat.Client{HTTP: srv.Client(), Policies: policies},
		priceSync: rec,
		upstreams: upstream.NewBoard(),
		cache:     newModelsInventoryCache(testResponder.log, time.Hour, func() time.Time { return time.Unix(1, 0) }),
		syncLife:  context.Background(),
	}
	b, _ := reg.Backend("gemini_paid")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := h.fetchBackendModelsAtURL(ctx, "", b, srv.URL+"/v1/models", backendHostPriceSyncEnabled(b.ID)); err != nil {
		t.Fatal(err)
	}
	h.applyHostPricesForBackend(b, allowedDownstreamModels(b))
	if len(rec.calls) != 0 {
		t.Fatalf("calls=%v", rec.calls)
	}
}
