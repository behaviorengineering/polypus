package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

func TestHostRateOpenRouter(t *testing.T) {
	raw := []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"0.0000025","completion":"0.00001"}}]}`)
	got, err := ParseOpenRouterModelRate("openai/gpt-4o", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 2.5 || got.OutputUSDPerMillion != 10 {
		t.Fatalf("got %+v", got)
	}
	if got.CacheReadUSDPerMillion != nil || got.CacheWriteUSDPerMillion != nil {
		t.Fatalf("cache rates %+v, want omitted", got)
	}
	_, err = ParseOpenRouterModelRate("openai/gpt-4o", []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"","completion":"0.01"}}]}`))
	if !errors.Is(err, ErrHostRateMiss) {
		t.Fatalf("err=%v", err)
	}
}

func TestHostRateOpenRouterCache(t *testing.T) {
	raw := []byte(`{"data":[{"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375"}}]}`)
	got, err := ParseOpenRouterModelRate("anthropic/claude-sonnet-4.5", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 3 || got.OutputUSDPerMillion != 15 {
		t.Fatalf("prompt/completion %+v", got)
	}
	if got.CacheReadUSDPerMillion == nil || *got.CacheReadUSDPerMillion != 0.3 {
		t.Fatalf("cache read %+v", ptrVal(got.CacheReadUSDPerMillion))
	}
	if got.CacheWriteUSDPerMillion == nil || *got.CacheWriteUSDPerMillion != 3.75 {
		t.Fatalf("cache write %+v", ptrVal(got.CacheWriteUSDPerMillion))
	}
}

func TestHostRateOpenRouterCacheZero(t *testing.T) {
	raw := []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"0.0000025","completion":"0.00001","input_cache_read":"0","input_cache_write":""}}]}`)
	got, err := ParseOpenRouterModelRate("openai/gpt-4o", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.CacheReadUSDPerMillion == nil || *got.CacheReadUSDPerMillion != 0 {
		t.Fatalf("cache read %+v, want published 0", ptrVal(got.CacheReadUSDPerMillion))
	}
	if got.CacheWriteUSDPerMillion != nil {
		t.Fatalf("cache write %+v, want omitted", ptrVal(got.CacheWriteUSDPerMillion))
	}
}

func TestPhoenixCostsFromRateOmitsMissingCache(t *testing.T) {
	costs := phoenixCostsFromRate(HostModelRate{InputUSDPerMillion: 1, OutputUSDPerMillion: 2})
	if len(costs) != 2 {
		t.Fatalf("costs %d, want 2", len(costs))
	}
	if costs[0].TokenType != phoenixTokenTypeInput || costs[1].TokenType != phoenixTokenTypeOutput {
		t.Fatalf("types %v", costs)
	}
}

func TestPhoenixCostsFromRateIncludesCache(t *testing.T) {
	read, write := 0.3, 3.75
	costs := phoenixCostsFromRate(HostModelRate{
		InputUSDPerMillion: 3, OutputUSDPerMillion: 15,
		CacheReadUSDPerMillion: &read, CacheWriteUSDPerMillion: &write,
	})
	if len(costs) != 4 {
		t.Fatalf("costs %d, want 4", len(costs))
	}
	if costs[2].TokenType != phoenixTokenTypeCacheRead || costs[2].Kind != phoenixTokenKindPrompt || costs[2].CostPerMillionTokens != 0.3 {
		t.Fatalf("cache read %+v", costs[2])
	}
	if costs[3].TokenType != phoenixTokenTypeCacheWrite || costs[3].Kind != phoenixTokenKindPrompt || costs[3].CostPerMillionTokens != 3.75 {
		t.Fatalf("cache write %+v", costs[3])
	}
}

func TestAttachHostPricingOpenRouterCache(t *testing.T) {
	b := config.BackendDef{ID: hostPriceBackendOpenRouter, BaseURL: "https://openrouter.ai/api/v1"}
	raw := []byte(`{"data":[{"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375"}}]}`)
	got := attachHostPricing(b, []openaiModel{{
		ID: "openrouter/anthropic/claude-sonnet-4.5", Object: objectModel, OwnedBy: hostPriceBackendOpenRouter,
	}}, raw)
	if len(got) != 1 || got[0].Pricing == nil {
		t.Fatalf("pricing %+v", got)
	}
	p := got[0].Pricing
	if p.Prompt != 3 || p.Completion != 15 || p.Unit != modelPricingUnit {
		t.Fatalf("prompt/completion %+v", p)
	}
	if p.CacheRead == nil || *p.CacheRead != 0.3 || p.CacheWrite == nil || *p.CacheWrite != 3.75 {
		t.Fatalf("cache %+v", p)
	}
	enc, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	s := string(enc)
	for _, want := range []string{`"pricing"`, `"cache_read":0.3`, `"cache_write":3.75`, `"unit":"usd_per_million_tokens"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("json %s, want %s", s, want)
		}
	}
}

func TestAttachHostPricingOmitsUnknownModel(t *testing.T) {
	b := config.BackendDef{ID: hostPriceBackendOpenRouter, BaseURL: "https://openrouter.ai/api/v1"}
	raw := []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"0.0000025","completion":"0.00001"}}]}`)
	got := attachHostPricing(b, []openaiModel{{ID: "openrouter/other/model", Object: objectModel}}, raw)
	if got[0].Pricing != nil {
		t.Fatalf("pricing %+v, want omitted", got[0].Pricing)
	}
}

func ptrVal(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func priceSyncTestCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestHostPriceSyncConfigRequiresBaseURL(t *testing.T) {
	t.Parallel()
	err := (HostPriceSyncConfig{}).SyncAllowListed(priceSyncTestCtx(t), hostPriceBackendCFLocal, "cloudflare",
		[]string{"@cf/google/gemma-4-26b-a4b-it"}, []byte(`{"result":[]}`))
	if derrors.CodeOf(err) != derrors.CodeInvalid {
		t.Fatalf("want invalid, got %v", err)
	}
}

func TestHostPriceSyncConfigRequiresDeadline(t *testing.T) {
	t.Parallel()
	err := (HostPriceSyncConfig{BaseURL: "http://127.0.0.1:6006"}).SyncAllowListed(context.Background(),
		hostPriceBackendCFLocal, "cloudflare", []string{"@cf/x"}, []byte(`{"result":[]}`))
	if derrors.CodeOf(err) != derrors.CodeFailedPrecondition {
		t.Fatalf("want failed precondition, got %v", err)
	}
}

func TestHostPriceSyncConfigCloudflareCreate(t *testing.T) {
	var createN int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "generativeModels"):
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[]}}}`))
		case strings.Contains(req.Query, "createModel"):
			createN++
			_, _ = w.Write([]byte(`{"data":{"createModel":{"model":{"id":"m1"}}}}`))
		default:
			http.Error(w, "unknown", http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	raw := []byte(`{"result":[{"name":"@cf/polypus/host-price-smoke-test","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":1000},{"unit":"per M output tokens","price":2000}]}]}]}`)
	err := (HostPriceSyncConfig{BaseURL: srv.URL, HTTPClient: srv.Client()}).SyncAllowListed(
		priceSyncTestCtx(t), hostPriceBackendCFLocal, "cloudflare",
		[]string{"@cf/polypus/host-price-smoke-test"}, raw)
	if err != nil {
		t.Fatal(err)
	}
	if createN != 1 {
		t.Fatalf("create=%d", createN)
	}
}

func TestHostRateDeepInfraFull(t *testing.T) {
	raw := []byte(`{"data":[{"id":"google/gemma-4-26B-A4B-it","metadata":{"pricing":{"input_tokens":0.07,"output_tokens":0.34}}}]}`)
	got, err := ParseDeepInfraModelRate("google/gemma-4-26B-A4B-it", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 0.07 || got.OutputUSDPerMillion != 0.34 {
		t.Fatalf("got %+v", got)
	}
}

func TestHostRateDeepInfraPartialMiss(t *testing.T) {
	raw := []byte(`{"object":"list","data":[{"id":"google/gemma-3-27b-it","metadata":{"pricing":{"input_tokens":0.1}}}]}`)
	_, err := ParseDeepInfraModelRate("google/gemma-3-27b-it", raw)
	if !errors.Is(err, ErrHostRateMiss) {
		t.Fatalf("err=%v", err)
	}
}

func TestHostRateCloudflare(t *testing.T) {
	raw := []byte(`{"result":[{"name":"@cf/google/gemma-4-26b-a4b-it","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0.03},{"unit":"per M output tokens","price":0.12}]}]}]}`)
	got, err := ParseCloudflareSearchModelRate("@cf/google/gemma-4-26b-a4b-it", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 0.03 || got.OutputUSDPerMillion != 0.12 {
		t.Fatalf("got %+v", got)
	}
}

func TestHostRateCloudflareZeroRate(t *testing.T) {
	raw := []byte(`{"result":[{"name":"@cf/free","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0},{"unit":"per M output tokens","price":0}]}]}]}`)
	got, err := ParseCloudflareSearchModelRate("@cf/free", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 0 || got.OutputUSDPerMillion != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestPhoenixPriceSyncCreateSkipUpdate(t *testing.T) {
	var mu sync.Mutex
	var createN, updateN int
	var haveRow bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(req.Query, "generativeModels"):
			w.Header().Set("Content-Type", "application/json")
			if !haveRow {
				_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[]}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[{"node":{"id":"m1","provider":"cf_local","namePattern":"^@cf/google/gemma-4-26b-a4b-it$","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":0.03},{"tokenType":"output","kind":"COMPLETION","costPerMillionTokens":0.12}]}}]}}}`))
		case strings.Contains(req.Query, "createModel"):
			createN++
			haveRow = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"createModel":{"model":{"id":"m1"}}}}`))
		case strings.Contains(req.Query, "updateModel"):
			updateN++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"updateModel":{"model":{"id":"m1"}}}}`))
		default:
			http.Error(w, "unknown", http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	sync := newPhoenixHostPriceSync(srv.URL, "", nil, srv.Client())
	cfRaw := []byte(`{"result":[{"name":"@cf/google/gemma-4-26b-a4b-it","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0.03},{"unit":"per M output tokens","price":0.12}]}]}]}`)
	down := "@cf/google/gemma-4-26b-a4b-it"
	ctx := priceSyncTestCtx(t)
	if err := sync.(*phoenixHostPriceSync).SyncAllowListed(ctx, hostPriceBackendCFLocal, "cloudflare", []string{down}, cfRaw); err != nil {
		t.Fatal(err)
	}
	if err := sync.(*phoenixHostPriceSync).SyncAllowListed(ctx, hostPriceBackendCFLocal, "cloudflare", []string{down}, cfRaw); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if createN != 1 || updateN != 0 {
		t.Fatalf("create=%d update=%d", createN, updateN)
	}
	mu.Unlock()

	cfRaw2 := []byte(`{"result":[{"name":"@cf/google/gemma-4-26b-a4b-it","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0.05},{"unit":"per M output tokens","price":0.12}]}]}]}`)
	if err := sync.(*phoenixHostPriceSync).SyncAllowListed(ctx, hostPriceBackendCFLocal, "cloudflare", []string{down}, cfRaw2); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if updateN != 1 {
		t.Fatalf("update calls=%d", updateN)
	}
	mu.Unlock()
}

func TestPhoenixPriceSyncOpenRouterCache(t *testing.T) {
	var mu sync.Mutex
	var createN, updateN int
	var haveRow bool
	var createdCosts []phoenixTokenPriceInput
	rowJSON := func() []byte {
		return []byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[{"node":{"id":"m1","provider":"openrouter","namePattern":"^anthropic/claude-sonnet-4\\.5$","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":3},{"tokenType":"output","kind":"COMPLETION","costPerMillionTokens":15},{"tokenType":"cache_read","kind":"PROMPT","costPerMillionTokens":0.3},{"tokenType":"cache_write","kind":"PROMPT","costPerMillionTokens":3.75}]}}]}}}`)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(req.Query, "generativeModels"):
			w.Header().Set("Content-Type", "application/json")
			if !haveRow {
				_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[]}}}`))
				return
			}
			_, _ = w.Write(rowJSON())
		case strings.Contains(req.Query, "createModel"):
			createN++
			haveRow = true
			var vars struct {
				Input phoenixCreateModelInput `json:"input"`
			}
			_ = json.Unmarshal(req.Variables, &vars)
			createdCosts = vars.Input.Costs
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"createModel":{"model":{"id":"m1"}}}}`))
		case strings.Contains(req.Query, "updateModel"):
			updateN++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"updateModel":{"model":{"id":"m1"}}}}`))
		default:
			http.Error(w, "unknown", http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	sync := newPhoenixHostPriceSync(srv.URL, "", nil, srv.Client())
	raw := []byte(`{"data":[{"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375"}}]}`)
	down := "anthropic/claude-sonnet-4.5"
	ctx := priceSyncTestCtx(t)
	if err := sync.(*phoenixHostPriceSync).SyncAllowListed(ctx, hostPriceBackendOpenRouter, "openrouter", []string{down}, raw); err != nil {
		t.Fatal(err)
	}
	if err := sync.(*phoenixHostPriceSync).SyncAllowListed(ctx, hostPriceBackendOpenRouter, "openrouter", []string{down}, raw); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if createN != 1 || updateN != 0 {
		t.Fatalf("create=%d update=%d", createN, updateN)
	}
	if len(createdCosts) != 4 {
		t.Fatalf("create costs %d, want 4: %+v", len(createdCosts), createdCosts)
	}
	if createdCosts[2].TokenType != phoenixTokenTypeCacheRead || createdCosts[2].CostPerMillionTokens != 0.3 {
		t.Fatalf("create cache read %+v", createdCosts[2])
	}
	if createdCosts[3].TokenType != phoenixTokenTypeCacheWrite || createdCosts[3].CostPerMillionTokens != 3.75 {
		t.Fatalf("create cache write %+v", createdCosts[3])
	}
	mu.Unlock()

	raw2 := []byte(`{"data":[{"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000006","input_cache_write":"0.00000375"}}]}`)
	if err := sync.(*phoenixHostPriceSync).SyncAllowListed(ctx, hostPriceBackendOpenRouter, "openrouter", []string{down}, raw2); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if updateN != 1 {
		t.Fatalf("update calls=%d", updateN)
	}
	mu.Unlock()
}

func TestPhoenixPriceSyncUpdatesExistingWhenCacheMissing(t *testing.T) {
	var mu sync.Mutex
	var updateN int
	var updatedCosts []phoenixTokenPriceInput
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(req.Query, "generativeModels"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[{"node":{"id":"m1","provider":"openrouter","namePattern":"^google/gemini-3-flash-preview$","kind":"CUSTOM","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":0.5},{"tokenType":"output","kind":"COMPLETION","costPerMillionTokens":3}]}}]}}}`))
		case strings.Contains(req.Query, "updateModel"):
			updateN++
			var vars struct {
				Input phoenixUpdateModelInput `json:"input"`
			}
			_ = json.Unmarshal(req.Variables, &vars)
			updatedCosts = vars.Input.Costs
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"updateModel":{"model":{"id":"m1"}}}}`))
		case strings.Contains(req.Query, "createModel"):
			t.Error("createModel must not run for an existing custom row")
			http.Error(w, "create", http.StatusBadRequest)
		default:
			http.Error(w, "unknown", http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	sync := newPhoenixHostPriceSync(srv.URL, "", nil, srv.Client())
	raw := []byte(`{"data":[{"id":"google/gemini-3-flash-preview","pricing":{"prompt":"0.0000005","completion":"0.000003","input_cache_read":"0.00000005","input_cache_write":"0.0000000833333333"}}]}`)
	if err := sync.(*phoenixHostPriceSync).SyncAllowListed(priceSyncTestCtx(t), hostPriceBackendOpenRouter, "openrouter", []string{"google/gemini-3-flash-preview"}, raw); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if updateN != 1 {
		t.Fatalf("update=%d", updateN)
	}
	if len(updatedCosts) != 4 {
		t.Fatalf("update costs %d, want 4: %+v", len(updatedCosts), updatedCosts)
	}
	if updatedCosts[2].TokenType != phoenixTokenTypeCacheRead || updatedCosts[3].TokenType != phoenixTokenTypeCacheWrite {
		t.Fatalf("update costs %+v", updatedCosts)
	}
}

func TestPhoenixListGenerativeModelsStopsAtBuiltIn(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"edges":[{"node":{"id":"c1","provider":"openrouter","namePattern":"^google/gemini-3-flash-preview$","kind":"CUSTOM","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":0.5},{"tokenType":"output","kind":"COMPLETION","costPerMillionTokens":3}]}}]}}}`))
		case 2:
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"edges":[{"node":{"id":"b1","provider":null,"namePattern":"^gpt-4o$","kind":"BUILT_IN","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":2.5}]}}]}}}`))
		default:
			t.Errorf("list page %d, want stop after built-in", n)
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[]}}}`))
		}
	}))
	t.Cleanup(srv.Close)

	sync := newPhoenixHostPriceSync(srv.URL, "", nil, srv.Client()).(*phoenixHostPriceSync)
	rows, err := sync.listGenerativeModels(priceSyncTestCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if listN != 2 {
		t.Fatalf("list pages=%d, want 2", listN)
	}
	if len(rows) != 1 || rows[0].id != "c1" {
		t.Fatalf("rows %+v, want the custom page only", rows)
	}
}

func TestHostPriceSyncContextSurvivesDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(2 * time.Millisecond)
	if ctx.Err() == nil {
		t.Fatal("parent deadline must have passed")
	}
	syncCtx, stop := hostPriceSyncContext(ctx)
	defer stop()
	if syncCtx.Err() != nil {
		t.Fatalf("sync ctx err=%v, want live after models deadline", syncCtx.Err())
	}
}

func TestHostPriceSyncContextHonorsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	syncCtx, stop := hostPriceSyncContext(ctx)
	defer stop()
	if syncCtx.Err() == nil {
		t.Fatal("canceled parent must stay canceled")
	}
}

func TestPhoenixGraphQLRetriesHTTP503(t *testing.T) {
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

	sync := newPhoenixHostPriceSync(srv.URL, "", nil, srv.Client()).(*phoenixHostPriceSync)
	sync.policies = outbound.NewPoliciesWith(outbound.Backoff{Min: time.Millisecond, Max: 2 * time.Millisecond})
	rows, err := sync.listGenerativeModels(priceSyncTestCtx(t))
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

func TestPhoenixSyncContinuesAfterUpdateError(t *testing.T) {
	var mu sync.Mutex
	var updateN int
	var updated []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "generativeModels"):
			_, _ = w.Write([]byte(`{"data":{"generativeModels":{"pageInfo":{"hasNextPage":false},"edges":[{"node":{"id":"m1","provider":"openrouter","namePattern":"^google/gemini-2\\.5-flash$","kind":"CUSTOM","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":0.3},{"tokenType":"output","kind":"COMPLETION","costPerMillionTokens":2.5}]}},{"node":{"id":"m2","provider":"openrouter","namePattern":"^google/gemini-3-flash-preview$","kind":"CUSTOM","tokenPrices":[{"tokenType":"input","kind":"PROMPT","costPerMillionTokens":0.5},{"tokenType":"output","kind":"COMPLETION","costPerMillionTokens":3}]}}]}}}`))
		case strings.Contains(req.Query, "updateModel"):
			mu.Lock()
			updateN++
			n := updateN
			mu.Unlock()
			if n == 1 {
				_, _ = w.Write([]byte(`{"errors":[{"message":"busy"}]}`))
				return
			}
			var vars struct {
				Input phoenixUpdateModelInput `json:"input"`
			}
			_ = json.Unmarshal(req.Variables, &vars)
			mu.Lock()
			updated = append(updated, vars.Input.Name)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"data":{"updateModel":{"model":{"id":"m2"}}}}`))
		default:
			http.Error(w, "unknown", http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	raw := []byte(`{"data":[{"id":"google/gemini-2.5-flash","pricing":{"prompt":"0.0000003","completion":"0.0000025","input_cache_read":"0.00000003","input_cache_write":"0.000000083"}},{"id":"google/gemini-3-flash-preview","pricing":{"prompt":"0.0000005","completion":"0.000003","input_cache_read":"0.00000005","input_cache_write":"0.000000083"}}]}`)
	sync := newPhoenixHostPriceSync(srv.URL, "", nil, srv.Client())
	err := sync.(*phoenixHostPriceSync).SyncAllowListed(priceSyncTestCtx(t), hostPriceBackendOpenRouter, "openrouter", []string{"google/gemini-2.5-flash", "google/gemini-3-flash-preview"}, raw)
	if err == nil {
		t.Fatal("want joined update error")
	}
	mu.Lock()
	defer mu.Unlock()
	if updateN != 2 {
		t.Fatalf("update=%d, want both models attempted", updateN)
	}
	if len(updated) != 1 || updated[0] != "openrouter/google/gemini-3-flash-preview" {
		t.Fatalf("updated %v", updated)
	}
}
