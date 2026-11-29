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
	_, err = ParseOpenRouterModelRate("openai/gpt-4o", []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"","completion":"0.01"}}]}`))
	if !errors.Is(err, ErrHostRateMiss) {
		t.Fatalf("err=%v", err)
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
	ctx := context.Background()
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
