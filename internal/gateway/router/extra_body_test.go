package router

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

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
	got := decodeObject(t, out)
	if got["service_tier"] != "flex" {
		t.Fatalf("service_tier: %v", got["service_tier"])
	}
	only := jsonList(t, jsonObject(t, got["provider"], "provider")["only"], "provider.only")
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
	got := decodeObject(t, out)
	if got["service_tier"] != "default" {
		t.Fatalf("service_tier: %v", got["service_tier"])
	}
	provider := jsonObject(t, got["provider"], "provider")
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

func TestMergeOpenRouterExtraBodyRejectsNonObject(t *testing.T) {
	t.Parallel()
	b := lunaBackend()
	_, err := mergeOpenRouterExtraBody(b, "openai/gpt-6-luna", []byte(`{`))
	if err == nil {
		t.Fatal("expected error")
	}
	var syn *json.SyntaxError
	if !errors.As(err, &syn) {
		t.Fatalf("want JSON syntax cause, got %v", err)
	}
}

func TestChatCompletionRawSendsOpenRouterExtraBody(t *testing.T) {
	client, last := openRouterExtraBodyClient(t)
	_, err := client.ChatCompletionRaw(t.Context(), Call{
		BackendID: "openrouter",
		Model:     "openai/gpt-6-luna",
		Body:      []byte(`{"model":"openai/gpt-6-luna","messages":[{"role":"user","content":"hi"}]}`),
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertPinnedProvider(t, last())
}

func TestChatCompletionStreamRawSendsOpenRouterExtraBody(t *testing.T) {
	client, last := openRouterExtraBodyClient(t)
	chunks, errs, err := client.ChatCompletionStreamRaw(t.Context(), Call{
		BackendID: "openrouter",
		Model:     "openai/gpt-6-luna",
		Body:      []byte(`{"model":"openai/gpt-6-luna","stream":true,"messages":[{"role":"user","content":"hi"}]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	for range chunks {
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	assertPinnedProvider(t, last())
}

func TestChatCompletionRawKeepsClientServiceTier(t *testing.T) {
	client, last := openRouterExtraBodyClient(t)
	_, err := client.ChatCompletionRaw(t.Context(), Call{
		BackendID: "openrouter",
		Model:     "openai/gpt-6-luna",
		Body:      []byte(`{"model":"openai/gpt-6-luna","service_tier":"default","messages":[{"role":"user","content":"hi"}]}`),
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := last()
	if got["service_tier"] != "default" {
		t.Fatalf("service_tier: %v", got["service_tier"])
	}
	only := jsonList(t, jsonObject(t, got["provider"], "provider")["only"], "provider.only")
	if len(only) != 1 || only[0] != "openai" {
		t.Fatalf("provider: %v", got["provider"])
	}
}

func openRouterExtraBodyClient(t *testing.T) (*Client, func() map[string]any) {
	t.Helper()
	t.Setenv("POLYPUS_SWITCHYARD", "0")
	var mu sync.Mutex
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		mu.Lock()
		last = body
		mu.Unlock()
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	cfg := config.RouterConfig{
		Timeouts: config.DefaultTimeouts(),
		Backends: map[string]config.BackendDef{
			"openrouter": {
				ID:           "openrouter",
				BaseURL:      srv.URL + "/v1",
				Capabilities: []config.Capability{config.CapChat},
				Models:       lunaBackend().Models,
			},
		},
	}
	client, err := NewClient(t.Context(), cfg, WithLogger(testLogger()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client, func() map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

func assertPinnedProvider(t *testing.T, got map[string]any) {
	t.Helper()
	if got["service_tier"] != "flex" {
		t.Fatalf("service_tier: %v", got["service_tier"])
	}
	only := jsonList(t, jsonObject(t, got["provider"], "provider")["only"], "provider.only")
	if len(only) != 1 || only[0] != "openai" {
		t.Fatalf("provider: %v", got["provider"])
	}
}

func decodeObject(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func jsonObject(t *testing.T, v any, name string) map[string]any {
	t.Helper()
	obj, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s: %T %v", name, v, v)
	}
	return obj
}

func jsonList(t *testing.T, v any, name string) []any {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: %T %v", name, v, v)
	}
	return list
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
