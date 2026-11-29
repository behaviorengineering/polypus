package router

import (
	"encoding/json"
	"fmt"

	"github.com/behaviorengineering/polypus/internal/config"
)

// mergeOpenRouterExtraBody adds configured top-level fields to an OpenRouter chat
// body. A key the client already set is left as the client sent it.
func mergeOpenRouterExtraBody(b config.BackendDef, model string, body []byte) ([]byte, error) {
	fields := b.OpenRouterExtraBody(model)
	if len(fields) == 0 {
		return body, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, fmt.Errorf("chat body must be a JSON object: %w", err)
	}
	if obj == nil {
		return nil, fmt.Errorf("chat body must be a JSON object")
	}
	for key, value := range fields {
		if _, exists := obj[key]; exists {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		obj[key] = raw
	}
	return json.Marshal(obj)
}
