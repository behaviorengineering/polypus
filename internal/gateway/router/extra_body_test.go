package router

import (
	"encoding/json"
	"testing"

	"github.com/behaviorengineering/polypus/internal/config"
)

func TestMergeOpenRouterExtraBodyFillsMissingKeys(t *testing.T) {
	t.Parallel()
	b := lunaBackend()
	body := []byte(`{"model":"openrouter/openai/gpt-6-luna","messages":[]}`)
	out, err := mergeOpenRouterExtraBody(b, "openrouter/openai/gpt-6-luna", body)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["service_tier"] != "flex" {
		t.Fatalf("service_tier: %v", got["service_tier"])
	}
	provider, _ := got["provider"].(map[string]any)
	only, _ := provider["only"].([]any)
	if len(only) != 1 || only[0] != "openai" {
		t.Fatalf("provider: %v", got["provider"])
	}
}

func TestMergeOpenRouterExtraBodyClientWinsTopLevelKey(t *testing.T) {
	t.Parallel()
	b := lunaBackend()
	body := []byte(`{"model":"openai/gpt-6-luna","service_tier":"default","provider":{"sort":"throughput"}}`)
	out, err := mergeOpenRouterExtraBody(b, "openai/gpt-6-luna", body)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["service_tier"] != "default" {
		t.Fatalf("service_tier: %v", got["service_tier"])
	}
	provider, _ := got["provider"].(map[string]any)
	if provider["sort"] != "throughput" {
		t.Fatalf("provider: %v", got["provider"])
	}
	if _, ok := provider["only"]; ok {
		t.Fatalf("client provider object was merged with config: %v", provider)
	}
}

func TestMergeOpenRouterExtraBodySkipsOtherBackends(t *testing.T) {
	t.Parallel()
	b := config.BackendDef{ID: "cf_local", BaseURL: "http://127.0.0.1:1"}
	body := []byte(`{"model":"m"}`)
	out, err := mergeOpenRouterExtraBody(b, "m", body)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(body) {
		t.Fatalf("body changed: %s", out)
	}
}

func lunaBackend() config.BackendDef {
	return config.BackendDef{
		ID:      "openrouter",
		BaseURL: "https://openrouter.ai/api/v1",
		Models: &config.BackendModels{
			ExtraBody: map[string]map[string]any{
				"openai/gpt-6-luna": {
					"service_tier": "flex",
					"provider":     map[string]any{"only": []any{"openai"}},
				},
			},
		},
	}
}
