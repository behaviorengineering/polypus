package hostprices

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/behaviorengineering/polypus/internal/config"
)

// ErrRateMiss means the list payload has no usable token rate for that model.
var ErrRateMiss = errors.New("host model rate missing")

const (
	KindOpenRouter = "openrouter"
	KindDeepInfra  = "deepinfra"
	KindCloudflare = "cloudflare"
	backendCFLocal = "cf_local"
)

// Rate is USD per million tokens. Cache pointers are nil when the vendor list
// omitted that rate; a non-nil zero is a published free rate.
type Rate struct {
	InputUSDPerMillion      float64
	OutputUSDPerMillion     float64
	CacheReadUSDPerMillion  *float64
	CacheWriteUSDPerMillion *float64
}

// ParseRate reads one model's rate from a vendor models-list body.
func ParseRate(kind, downstream string, listJSON []byte) (Rate, error) {
	switch kind {
	case KindOpenRouter:
		return parseOpenRouter(downstream, listJSON)
	case KindDeepInfra:
		return parseDeepInfra(downstream, listJSON)
	case KindCloudflare:
		return parseCloudflare(downstream, listJSON)
	default:
		return Rate{}, ErrRateMiss
	}
}

func parseOpenRouter(modelID string, listJSON []byte) (Rate, error) {
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Prompt          string `json:"prompt"`
				Completion      string `json:"completion"`
				InputCacheRead  string `json:"input_cache_read"`
				InputCacheWrite string `json:"input_cache_write"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listJSON, &list); err != nil {
		return Rate{}, err
	}
	for _, m := range list.Data {
		if m.ID != modelID {
			continue
		}
		in, err := usdPerTokenToPerMillion(m.Pricing.Prompt)
		if err != nil {
			return Rate{}, err
		}
		out, err := usdPerTokenToPerMillion(m.Pricing.Completion)
		if err != nil {
			return Rate{}, err
		}
		cacheRead, err := usdPerTokenToPerMillionOptional(m.Pricing.InputCacheRead)
		if err != nil {
			return Rate{}, err
		}
		cacheWrite, err := usdPerTokenToPerMillionOptional(m.Pricing.InputCacheWrite)
		if err != nil {
			return Rate{}, err
		}
		return Rate{
			InputUSDPerMillion:      in,
			OutputUSDPerMillion:     out,
			CacheReadUSDPerMillion:  cacheRead,
			CacheWriteUSDPerMillion: cacheWrite,
		}, nil
	}
	return Rate{}, ErrRateMiss
}

func parseDeepInfra(modelID string, listJSON []byte) (Rate, error) {
	var list struct {
		Data []struct {
			ID       string `json:"id"`
			Metadata struct {
				Pricing map[string]float64 `json:"pricing"`
			} `json:"metadata"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listJSON, &list); err != nil {
		return Rate{}, err
	}
	for _, m := range list.Data {
		if m.ID != modelID {
			continue
		}
		in, okIn := m.Metadata.Pricing["input_tokens"]
		out, okOut := m.Metadata.Pricing["output_tokens"]
		if !okIn || !okOut {
			return Rate{}, ErrRateMiss
		}
		return Rate{InputUSDPerMillion: in, OutputUSDPerMillion: out}, nil
	}
	return Rate{}, ErrRateMiss
}

func parseCloudflare(modelID string, searchJSON []byte) (Rate, error) {
	var body struct {
		Result []struct {
			Name       string `json:"name"`
			Properties []struct {
				PropertyID string          `json:"property_id"`
				Value      json.RawMessage `json:"value"`
			} `json:"properties"`
		} `json:"result"`
	}
	if err := json.Unmarshal(searchJSON, &body); err != nil {
		return Rate{}, err
	}
	want := config.NormalizeDownstream(backendCFLocal, modelID)
	for _, entry := range body.Result {
		name := normalizeWorkersAIModelID(entry.Name)
		if name != want && name != modelID {
			continue
		}
		for _, prop := range entry.Properties {
			if prop.PropertyID != "price" {
				continue
			}
			rate, err := parseCloudflarePriceProperty(prop.Value)
			if err != nil {
				return Rate{}, err
			}
			return rate, nil
		}
		return Rate{}, ErrRateMiss
	}
	return Rate{}, ErrRateMiss
}

func normalizeWorkersAIModelID(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "@") {
		return name
	}
	if strings.Contains(name, "/") {
		return "@cf/" + strings.TrimPrefix(name, "cf/")
	}
	return name
}

func parseCloudflarePriceProperty(raw json.RawMessage) (Rate, error) {
	var rates []struct {
		Unit  string  `json:"unit"`
		Price float64 `json:"price"`
	}
	if err := json.Unmarshal(raw, &rates); err != nil {
		return Rate{}, ErrRateMiss
	}
	var in, out float64
	var gotIn, gotOut bool
	for _, r := range rates {
		switch r.Unit {
		case "per M input tokens":
			in, gotIn = r.Price, true
		case "per M output tokens":
			out, gotOut = r.Price, true
		}
	}
	if !gotIn || !gotOut {
		return Rate{}, ErrRateMiss
	}
	return Rate{InputUSDPerMillion: in, OutputUSDPerMillion: out}, nil
}

func usdPerTokenToPerMillion(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, ErrRateMiss
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, ErrRateMiss
	}
	return f * 1_000_000, nil
}

func usdPerTokenToPerMillionOptional(raw string) (*float64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	v, err := usdPerTokenToPerMillion(raw)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func ratesEqual(a, b Rate) bool {
	return floatEqual(a.InputUSDPerMillion, b.InputUSDPerMillion) &&
		floatEqual(a.OutputUSDPerMillion, b.OutputUSDPerMillion) &&
		optionalRateEqual(a.CacheReadUSDPerMillion, b.CacheReadUSDPerMillion) &&
		optionalRateEqual(a.CacheWriteUSDPerMillion, b.CacheWriteUSDPerMillion)
}

func optionalRateEqual(a, b *float64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return floatEqual(*a, *b)
}

func floatEqual(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}
