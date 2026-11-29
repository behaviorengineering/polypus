package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

// ErrHostRateMiss means the list payload has no usable token rate for that model.
var ErrHostRateMiss = errors.New("host model rate missing")

// HostModelRate is USD per million tokens.
type HostModelRate struct {
	InputUSDPerMillion  float64
	OutputUSDPerMillion float64
}

const (
	hostPriceBackendCFLocal    = "cf_local"
	hostPriceBackendOpenRouter = "openrouter"
	hostPriceBackendDeepInfra  = "deepinfra"
	phoenixTokenTypeInput      = "input"
	phoenixTokenTypeOutput     = "output"
	phoenixTokenKindPrompt     = "PROMPT"
	phoenixTokenKindCompletion = "COMPLETION"
)

var hostPriceSyncBackends = map[string]struct{}{
	hostPriceBackendCFLocal:    {},
	hostPriceBackendOpenRouter: {},
	hostPriceBackendDeepInfra:  {},
}

// hostPriceKindFor reports which list parser to use for this backend.
func hostPriceKindFor(b config.BackendDef) string {
	switch {
	case b.IsCloudflareExtension():
		return "cloudflare"
	case b.IsOpenRouter():
		return "openrouter"
	case b.ID == hostPriceBackendDeepInfra || isDeepInfraHost(b.BaseURL):
		return "deepinfra"
	default:
		return ""
	}
}

func backendHostPriceSyncEnabled(backendID string) bool {
	_, ok := hostPriceSyncBackends[backendID]
	return ok
}

func allowedDownstreamModels(b config.BackendDef) []string {
	if b.Models == nil || !b.Models.HasAllowGate() {
		return nil
	}
	out := make([]string, 0, len(b.Models.Allow))
	seen := make(map[string]struct{}, len(b.Models.Allow))
	for _, entry := range b.Models.Allow {
		down := config.NormalizeDownstream(b.ID, entry)
		if down == "" {
			continue
		}
		if _, dup := seen[down]; dup {
			continue
		}
		seen[down] = struct{}{}
		out = append(out, down)
	}
	return out
}

// ParseOpenRouterModelRate reads pricing.prompt and pricing.completion (USD per token) for modelID.
func ParseOpenRouterModelRate(modelID string, listJSON []byte) (HostModelRate, error) {
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Prompt     string `json:"prompt"`
				Completion string `json:"completion"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listJSON, &list); err != nil {
		return HostModelRate{}, fmt.Errorf("openrouter models list: %w", err)
	}
	for _, m := range list.Data {
		if m.ID != modelID {
			continue
		}
		in, err := usdPerTokenToPerMillion(m.Pricing.Prompt)
		if err != nil {
			return HostModelRate{}, err
		}
		out, err := usdPerTokenToPerMillion(m.Pricing.Completion)
		if err != nil {
			return HostModelRate{}, err
		}
		return HostModelRate{InputUSDPerMillion: in, OutputUSDPerMillion: out}, nil
	}
	return HostModelRate{}, ErrHostRateMiss
}

// ParseDeepInfraModelRate reads metadata.pricing input_tokens and output_tokens (USD per million).
func ParseDeepInfraModelRate(modelID string, listJSON []byte) (HostModelRate, error) {
	var list struct {
		Data []struct {
			ID       string `json:"id"`
			Metadata struct {
				Pricing map[string]float64 `json:"pricing"`
			} `json:"metadata"`
		} `json:"data"`
	}
	if err := json.Unmarshal(listJSON, &list); err != nil {
		return HostModelRate{}, fmt.Errorf("deepinfra models list: %w", err)
	}
	for _, m := range list.Data {
		if m.ID != modelID {
			continue
		}
		in, okIn := m.Metadata.Pricing["input_tokens"]
		out, okOut := m.Metadata.Pricing["output_tokens"]
		if !okIn || !okOut {
			return HostModelRate{}, ErrHostRateMiss
		}
		return HostModelRate{InputUSDPerMillion: in, OutputUSDPerMillion: out}, nil
	}
	return HostModelRate{}, ErrHostRateMiss
}

// ParseCloudflareSearchModelRate reads the price property on a models/search result entry.
func ParseCloudflareSearchModelRate(modelID string, searchJSON []byte) (HostModelRate, error) {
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
		return HostModelRate{}, fmt.Errorf("cloudflare models search: %w", err)
	}
	want := config.NormalizeDownstream(hostPriceBackendCFLocal, modelID)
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
				return HostModelRate{}, err
			}
			return rate, nil
		}
		return HostModelRate{}, ErrHostRateMiss
	}
	return HostModelRate{}, ErrHostRateMiss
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

func parseCloudflarePriceProperty(raw json.RawMessage) (HostModelRate, error) {
	var rates []struct {
		Unit  string  `json:"unit"`
		Price float64 `json:"price"`
	}
	if err := json.Unmarshal(raw, &rates); err != nil {
		return HostModelRate{}, ErrHostRateMiss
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
		return HostModelRate{}, ErrHostRateMiss
	}
	return HostModelRate{InputUSDPerMillion: in, OutputUSDPerMillion: out}, nil
}

func parseHostModelRate(kind, downstream string, listJSON []byte) (HostModelRate, error) {
	switch kind {
	case "openrouter":
		return ParseOpenRouterModelRate(downstream, listJSON)
	case "deepinfra":
		return ParseDeepInfraModelRate(downstream, listJSON)
	case "cloudflare":
		return ParseCloudflareSearchModelRate(downstream, listJSON)
	default:
		return HostModelRate{}, ErrHostRateMiss
	}
}

func usdPerTokenToPerMillion(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, ErrHostRateMiss
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, ErrHostRateMiss
	}
	return f * 1_000_000, nil
}

// hostPriceSyncer writes provider-scoped Phoenix model rows.
type hostPriceSyncer interface {
	SyncAllowListed(ctx context.Context, backendID, kind string, allow []string, listJSON []byte) error
}

// newPhoenixHostPriceSync builds a syncer when baseURL is non-empty.
func newPhoenixHostPriceSync(baseURL, apiKey string, log *slog.Logger, httpClient *http.Client) hostPriceSyncer {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	if log == nil {
		log = slog.Default()
	}
	return &phoenixHostPriceSync{
		baseURL: baseURL,
		apiKey:  strings.TrimSpace(apiKey),
		log:     log,
		client:  httpClient,
	}
}

type phoenixHostPriceSync struct {
	baseURL string
	apiKey  string
	log     *slog.Logger
	client  *http.Client
}

type phoenixTokenPriceInput struct {
	TokenType            string  `json:"tokenType"`
	Kind                 string  `json:"kind"`
	CostPerMillionTokens float64 `json:"costPerMillionTokens"`
}

type phoenixCreateModelInput struct {
	Name        string                   `json:"name"`
	Provider    string                   `json:"provider"`
	NamePattern string                   `json:"namePattern"`
	Costs       []phoenixTokenPriceInput `json:"costs"`
}

type phoenixUpdateModelInput struct {
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Provider    string                   `json:"provider"`
	NamePattern string                   `json:"namePattern"`
	Costs       []phoenixTokenPriceInput `json:"costs"`
}

const (
	phoenixCreateModelMutation = `
mutation PhoenixCreateModel($input: CreateModelMutationInput!) {
  createModel(input: $input) {
    model { id name namePattern }
  }
}`
	phoenixUpdateModelMutation = `
mutation PhoenixUpdateModel($input: UpdateModelMutationInput!) {
  updateModel(input: $input) {
    model { id name namePattern }
  }
}`
	phoenixListGenerativeModelsQuery = `
query PhoenixGenerativeModels($after: String) {
  generativeModels(first: 100, after: $after) {
    pageInfo { hasNextPage endCursor }
    edges {
      node {
        id
        name
        provider
        namePattern
        tokenPrices { tokenType kind costPerMillionTokens }
      }
    }
  }
}`
)

func (s *phoenixHostPriceSync) SyncAllowListed(ctx context.Context, backendID, kind string, allow []string, listJSON []byte) error {
	if s == nil || len(listJSON) == 0 || len(allow) == 0 {
		return nil
	}
	existing, err := s.listGenerativeModels(ctx)
	if err != nil {
		return err
	}
	for _, down := range allow {
		rate, err := parseHostModelRate(kind, down, listJSON)
		if errors.Is(err, ErrHostRateMiss) {
			s.log.Debug("polypus: host price missing on list", "backend", backendID, "model", down)
			continue
		}
		if err != nil {
			return derrors.Wrap(err, derrors.CodeInvalid, "gateway.hostPriceSync", "parse rate").
				With("backend", backendID).With("model", down)
		}
		pattern := "^" + regexp.QuoteMeta(down) + "$"
		name := prefixModelID(backendID, down)
		costs := phoenixCostsFromRate(rate)
		if row, ok := findGenerativeModel(existing, backendID, pattern); ok {
			if ratesEqual(row, rate) {
				continue
			}
			if err := s.updateModel(ctx, phoenixUpdateModelInput{
				ID: row.id, Name: name, Provider: backendID, NamePattern: pattern, Costs: costs,
			}); err != nil {
				return err
			}
			continue
		}
		if err := s.createModel(ctx, phoenixCreateModelInput{
			Name: name, Provider: backendID, NamePattern: pattern, Costs: costs,
		}); err != nil {
			return err
		}
	}
	return nil
}

func phoenixCostsFromRate(rate HostModelRate) []phoenixTokenPriceInput {
	return []phoenixTokenPriceInput{
		{TokenType: phoenixTokenTypeInput, Kind: phoenixTokenKindPrompt, CostPerMillionTokens: rate.InputUSDPerMillion},
		{TokenType: phoenixTokenTypeOutput, Kind: phoenixTokenKindCompletion, CostPerMillionTokens: rate.OutputUSDPerMillion},
	}
}

type generativeModelRow struct {
	id            string
	provider      string
	namePattern   string
	inputUSDPerM  float64
	outputUSDPerM float64
}

func ratesEqual(row generativeModelRow, rate HostModelRate) bool {
	return floatEqual(row.inputUSDPerM, rate.InputUSDPerMillion) &&
		floatEqual(row.outputUSDPerM, rate.OutputUSDPerMillion)
}

func floatEqual(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}

func findGenerativeModel(rows []generativeModelRow, provider, pattern string) (generativeModelRow, bool) {
	for _, row := range rows {
		if row.provider != provider || row.namePattern != pattern {
			continue
		}
		return row, true
	}
	return generativeModelRow{}, false
}

func (s *phoenixHostPriceSync) listGenerativeModels(ctx context.Context) ([]generativeModelRow, error) {
	var out []generativeModelRow
	after := ""
	for {
		body, err := s.graphQL(ctx, phoenixListGenerativeModelsQuery, map[string]any{"after": nilIfEmpty(after)})
		if err != nil {
			return nil, err
		}
		var parsed struct {
			Data struct {
				GenerativeModels struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Edges []struct {
						Node struct {
							ID          string `json:"id"`
							Provider    string `json:"provider"`
							NamePattern string `json:"namePattern"`
							TokenPrices []struct {
								TokenType            string  `json:"tokenType"`
								Kind                 string  `json:"kind"`
								CostPerMillionTokens float64 `json:"costPerMillionTokens"`
							} `json:"tokenPrices"`
						} `json:"node"`
					} `json:"edges"`
				} `json:"generativeModels"`
			} `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, fmt.Errorf("phoenix graphql decode generativeModels: %w", err)
		}
		if len(parsed.Errors) > 0 {
			return nil, fmt.Errorf("phoenix graphql: %s", parsed.Errors[0].Message)
		}
		for _, edge := range parsed.Data.GenerativeModels.Edges {
			row := generativeModelRow{
				id:          edge.Node.ID,
				provider:    edge.Node.Provider,
				namePattern: edge.Node.NamePattern,
			}
			for _, p := range edge.Node.TokenPrices {
				switch {
				case p.TokenType == phoenixTokenTypeInput && p.Kind == phoenixTokenKindPrompt:
					row.inputUSDPerM = p.CostPerMillionTokens
				case p.TokenType == phoenixTokenTypeOutput && p.Kind == phoenixTokenKindCompletion:
					row.outputUSDPerM = p.CostPerMillionTokens
				}
			}
			out = append(out, row)
		}
		if !parsed.Data.GenerativeModels.PageInfo.HasNextPage {
			break
		}
		after = parsed.Data.GenerativeModels.PageInfo.EndCursor
	}
	return out, nil
}

func nilIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func (s *phoenixHostPriceSync) createModel(ctx context.Context, in phoenixCreateModelInput) error {
	_, err := s.graphQL(ctx, phoenixCreateModelMutation, map[string]any{"input": in})
	return err
}

func (s *phoenixHostPriceSync) updateModel(ctx context.Context, in phoenixUpdateModelInput) error {
	_, err := s.graphQL(ctx, phoenixUpdateModelMutation, map[string]any{"input": in})
	return err
}

func (s *phoenixHostPriceSync) graphQL(ctx context.Context, query string, variables any) ([]byte, error) {
	buf, err := json.Marshal(struct {
		Query     string `json:"query"`
		Variables any    `json:"variables,omitempty"`
	}{Query: query, Variables: variables})
	if err != nil {
		return nil, err
	}
	// Operator-configured Phoenix base; not request-derived.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/graphql", bytes.NewReader(buf)) //nolint:gosec // G704: base URL from PHOENIX_BASE_URL
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}
	resp, err := s.client.Do(req) //nolint:gosec // G704: same operator-configured Phoenix endpoint
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("phoenix graphql: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func (h modelsHandler) syncHostPricesOne(ctx context.Context, b config.BackendDef, down string, listJSON []byte) {
	if h.priceSync == nil || len(listJSON) == 0 || down == "" || !backendHostPriceSyncEnabled(b.ID) {
		return
	}
	kind := hostPriceKindFor(b)
	if kind == "" {
		return
	}
	if err := h.priceSync.SyncAllowListed(ctx, b.ID, kind, []string{down}, listJSON); err != nil {
		h.log.Warn("polypus: phoenix host price sync failed", "backend", b.ID, "model", down, "err", err)
	}
}

func (h modelsHandler) syncHostPrices(ctx context.Context, b config.BackendDef, listJSON []byte) {
	if h.priceSync == nil || len(listJSON) == 0 || !backendHostPriceSyncEnabled(b.ID) {
		return
	}
	kind := hostPriceKindFor(b)
	if kind == "" {
		return
	}
	allow := allowedDownstreamModels(b)
	if len(allow) == 0 {
		return
	}
	if err := h.priceSync.SyncAllowListed(ctx, b.ID, kind, allow, listJSON); err != nil {
		h.log.Warn("polypus: phoenix host price sync failed", "backend", b.ID, "err", err)
	}
}
