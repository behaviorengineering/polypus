package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/behaviorengineering/polypus/internal/config"
	"github.com/behaviorengineering/polypus/internal/hostprices"
)

func TestAttachHostPricingOpenRouterCache(t *testing.T) {
	t.Parallel()
	b := config.BackendDef{ID: hostPriceBackendOpenRouter, BaseURL: "https://openrouter.ai/api/v1"}
	raw := []byte(`{"data":[{"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.0000003","input_cache_write":"0.00000375"}}]}`)
	got := attachHostPricing(nil, b, []openaiModel{{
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
	t.Parallel()
	b := config.BackendDef{ID: hostPriceBackendOpenRouter, BaseURL: "https://openrouter.ai/api/v1"}
	raw := []byte(`{"data":[{"id":"openai/gpt-4o","pricing":{"prompt":"0.0000025","completion":"0.00001"}}]}`)
	got := attachHostPricing(nil, b, []openaiModel{{ID: "openrouter/other/model", Object: objectModel}}, raw)
	if got[0].Pricing != nil {
		t.Fatalf("pricing %+v, want omitted", got[0].Pricing)
	}
}

func TestHostPriceKindFor(t *testing.T) {
	t.Parallel()
	if hostPriceKindFor(config.BackendDef{ID: hostPriceBackendOpenRouter, BaseURL: "https://openrouter.ai/api/v1"}) != hostprices.KindOpenRouter {
		t.Fatal("openrouter")
	}
}
