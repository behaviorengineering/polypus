package hostprices

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestParseOpenRouter(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"0.0000025","completion":"0.00001"}}]}`)
	got, err := ParseRate(KindOpenRouter, "openai/gpt-4o", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 2.5 || got.OutputUSDPerMillion != 10 {
		t.Fatalf("got %+v", got)
	}
	if got.CacheReadUSDPerMillion != nil || got.CacheWriteUSDPerMillion != nil {
		t.Fatalf("cache rates %+v, want omitted", got)
	}
	_, err = ParseRate(KindOpenRouter, "openai/gpt-4o", []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"","completion":"0.01"}}]}`))
	if !errors.Is(err, ErrRateMiss) {
		t.Fatalf("err=%v", err)
	}
}

func TestParseOpenRouterCache(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"data":[{"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375"}}]}`)
	got, err := ParseRate(KindOpenRouter, "anthropic/claude-sonnet-4.5", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 3 || got.OutputUSDPerMillion != 15 {
		t.Fatalf("prompt/completion %+v", got)
	}
	if got.CacheReadUSDPerMillion == nil || *got.CacheReadUSDPerMillion != 0.3 {
		t.Fatalf("cache read %+v", got.CacheReadUSDPerMillion)
	}
	if got.CacheWriteUSDPerMillion == nil || *got.CacheWriteUSDPerMillion != 3.75 {
		t.Fatalf("cache write %+v", got.CacheWriteUSDPerMillion)
	}
}

func TestParseOpenRouterCacheZero(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"0.0000025","completion":"0.00001","input_cache_read":"0","input_cache_write":""}}]}`)
	got, err := ParseRate(KindOpenRouter, "openai/gpt-4o", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.CacheReadUSDPerMillion == nil || *got.CacheReadUSDPerMillion != 0 {
		t.Fatalf("cache read %+v, want published 0", got.CacheReadUSDPerMillion)
	}
	if got.CacheWriteUSDPerMillion != nil {
		t.Fatalf("cache write %+v, want omitted", got.CacheWriteUSDPerMillion)
	}
}

func TestParseDeepInfra(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"data":[{"id":"google/gemma-4-26B-A4B-it","metadata":{"pricing":{"input_tokens":0.07,"output_tokens":0.34}}}]}`)
	got, err := ParseRate(KindDeepInfra, "google/gemma-4-26B-A4B-it", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 0.07 || got.OutputUSDPerMillion != 0.34 {
		t.Fatalf("got %+v", got)
	}
	_, err = ParseRate(KindDeepInfra, "google/gemma-3-27b-it", []byte(`{"object":"list","data":[{"id":"google/gemma-3-27b-it","metadata":{"pricing":{"input_tokens":0.1}}}]}`))
	if !errors.Is(err, ErrRateMiss) {
		t.Fatalf("err=%v", err)
	}
}

func TestParseCloudflare(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"result":[{"name":"@cf/google/gemma-4-26b-a4b-it","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0.03},{"unit":"per M output tokens","price":0.12}]}]}]}`)
	got, err := ParseRate(KindCloudflare, "@cf/google/gemma-4-26b-a4b-it", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 0.03 || got.OutputUSDPerMillion != 0.12 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseCloudflareZeroRate(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"result":[{"name":"@cf/free","properties":[{"property_id":"price","value":[{"unit":"per M input tokens","price":0},{"unit":"per M output tokens","price":0}]}]}]}`)
	got, err := ParseRate(KindCloudflare, "@cf/free", raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.InputUSDPerMillion != 0 || got.OutputUSDPerMillion != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestCostsFromRateOmitsMissingCache(t *testing.T) {
	t.Parallel()
	costs := costsFromRate(Rate{InputUSDPerMillion: 1, OutputUSDPerMillion: 2})
	if len(costs) != 2 {
		t.Fatalf("costs %d, want 2", len(costs))
	}
	enc, _ := json.Marshal(costs)
	if string(enc) == "" {
		t.Fatal("empty")
	}
}
