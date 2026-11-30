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
	"time"

	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

// ErrHostRateMiss means the list payload has no usable token rate for that model.
var ErrHostRateMiss = errors.New("host model rate missing")

// HostModelRate is USD per million tokens. Cache pointers are nil when the
// vendor list omitted that rate; a non-nil zero is a published free rate.
type HostModelRate struct {
	InputUSDPerMillion      float64
	OutputUSDPerMillion     float64
	CacheReadUSDPerMillion  *float64
	CacheWriteUSDPerMillion *float64
}

const (
	hostPriceBackendCFLocal    = "cf_local"
	hostPriceBackendOpenRouter = "openrouter"
	hostPriceBackendDeepInfra  = "deepinfra"
	phoenixTokenTypeInput      = "input"
	phoenixTokenTypeOutput     = "output"
	phoenixTokenTypeCacheRead  = "cache_read"
	phoenixTokenTypeCacheWrite = "cache_write"
	phoenixTokenKindPrompt     = "PROMPT"
	phoenixTokenKindCompletion = "COMPLETION"
	phoenixModelKindBuiltIn    = "BUILT_IN"
	// phoenixHostPriceSyncTimeout bounds GraphQL list/upsert after the models
	// pass deadline is gone. Phoenix lists custom rows first, then hundreds of
	// LiteLLM built-ins; paging that tail under leftover warmup budget aborted
	// the upsert and left cache_read / cache_write off existing custom rows.
	phoenixHostPriceSyncTimeout = 30 * time.Second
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
// pricing.input_cache_read and pricing.input_cache_write are optional; empty keys stay unset.
func ParseOpenRouterModelRate(modelID string, listJSON []byte) (HostModelRate, error) {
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
		cacheRead, err := usdPerTokenToPerMillionOptional(m.Pricing.InputCacheRead)
		if err != nil {
			return HostModelRate{}, err
		}
		cacheWrite, err := usdPerTokenToPerMillionOptional(m.Pricing.InputCacheWrite)
		if err != nil {
			return HostModelRate{}, err
		}
		return HostModelRate{
			InputUSDPerMillion:      in,
			OutputUSDPerMillion:     out,
			CacheReadUSDPerMillion:  cacheRead,
			CacheWriteUSDPerMillion: cacheWrite,
		}, nil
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

const modelPricingUnit = "usd_per_million_tokens"

// modelPricing is USD per million tokens on GET /v1/models. Cache keys are
// omitted when the vendor list did not publish them.
type modelPricing struct {
	Prompt     float64  `json:"prompt"`
	Completion float64  `json:"completion"`
	CacheRead  *float64 `json:"cache_read,omitempty"`
	CacheWrite *float64 `json:"cache_write,omitempty"`
	Unit       string   `json:"unit"`
}

func attachHostPricing(b config.BackendDef, models []openaiModel, listJSON []byte) []openaiModel {
	if len(models) == 0 || len(listJSON) == 0 {
		return models
	}
	kind := hostPriceKindFor(b)
	if kind == "" {
		return models
	}
	for i := range models {
		down := config.NormalizeDownstream(b.ID, models[i].ID)
		if down == "" {
			continue
		}
		rate, err := parseHostModelRate(kind, down, listJSON)
		if err != nil {
			continue
		}
		models[i].Pricing = pricingFromHostRate(rate)
	}
	return models
}

func pricingFromHostRate(rate HostModelRate) *modelPricing {
	return &modelPricing{
		Prompt:     rate.InputUSDPerMillion,
		Completion: rate.OutputUSDPerMillion,
		CacheRead:  rate.CacheReadUSDPerMillion,
		CacheWrite: rate.CacheWriteUSDPerMillion,
		Unit:       modelPricingUnit,
	}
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

const opHostPriceSync = "gateway.hostPriceSync"

// HostPriceSyncConfig is Phoenix GraphQL access for the same Settings → Models
// upsert inventory warmup uses.
type HostPriceSyncConfig struct {
	BaseURL    string
	APIKey     string
	Logger     *slog.Logger
	HTTPClient *http.Client
}

// SyncAllowListed upserts Phoenix custom rows for allow-listed slugs from a
// backend models-list JSON body. Empty BaseURL is CodeInvalid.
func (c HostPriceSyncConfig) SyncAllowListed(ctx context.Context, backendID, kind string, allow []string, listJSON []byte) error {
	if ctx == nil {
		return derrors.New(derrors.CodeInvalid, opHostPriceSync, "context required")
	}
	if _, ok := ctx.Deadline(); !ok {
		return derrors.New(derrors.CodeFailedPrecondition, opHostPriceSync, "context deadline required")
	}
	syncer := newPhoenixHostPriceSync(c.BaseURL, c.APIKey, c.Logger, c.HTTPClient)
	if syncer == nil {
		return derrors.New(derrors.CodeInvalid, opHostPriceSync, "phoenix base URL required")
	}
	return syncer.SyncAllowListed(ctx, backendID, kind, allow, listJSON)
}

type phoenixHostPriceSync struct {
	baseURL  string
	apiKey   string
	log      *slog.Logger
	client   *http.Client
	policies *outbound.Policies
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
        kind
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
	var errs []error
	for _, down := range allow {
		rate, err := parseHostModelRate(kind, down, listJSON)
		if errors.Is(err, ErrHostRateMiss) {
			s.log.Debug("polypus: host price missing on list", "backend", backendID, "model", down)
			continue
		}
		if err != nil {
			s.log.Warn("polypus: host price parse failed", "backend", backendID, "model", down, "err", err)
			errs = append(errs, derrors.Wrap(err, derrors.CodeInvalid, opHostPriceSync, "parse rate").
				With("backend", backendID).With("model", down))
			continue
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
				s.log.Warn("polypus: phoenix host price update failed", "backend", backendID, "model", down, "err", err)
				errs = append(errs, err)
			}
			continue
		}
		if err := s.createModel(ctx, phoenixCreateModelInput{
			Name: name, Provider: backendID, NamePattern: pattern, Costs: costs,
		}); err != nil {
			s.log.Warn("polypus: phoenix host price create failed", "backend", backendID, "model", down, "err", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func phoenixCostsFromRate(rate HostModelRate) []phoenixTokenPriceInput {
	costs := []phoenixTokenPriceInput{
		{TokenType: phoenixTokenTypeInput, Kind: phoenixTokenKindPrompt, CostPerMillionTokens: rate.InputUSDPerMillion},
		{TokenType: phoenixTokenTypeOutput, Kind: phoenixTokenKindCompletion, CostPerMillionTokens: rate.OutputUSDPerMillion},
	}
	if rate.CacheReadUSDPerMillion != nil {
		costs = append(costs, phoenixTokenPriceInput{
			TokenType: phoenixTokenTypeCacheRead, Kind: phoenixTokenKindPrompt,
			CostPerMillionTokens: *rate.CacheReadUSDPerMillion,
		})
	}
	if rate.CacheWriteUSDPerMillion != nil {
		costs = append(costs, phoenixTokenPriceInput{
			TokenType: phoenixTokenTypeCacheWrite, Kind: phoenixTokenKindPrompt,
			CostPerMillionTokens: *rate.CacheWriteUSDPerMillion,
		})
	}
	return costs
}

type generativeModelRow struct {
	id                string
	provider          string
	namePattern       string
	inputUSDPerM      float64
	outputUSDPerM     float64
	cacheReadUSDPerM  *float64
	cacheWriteUSDPerM *float64
}

func ratesEqual(row generativeModelRow, rate HostModelRate) bool {
	return floatEqual(row.inputUSDPerM, rate.InputUSDPerMillion) &&
		floatEqual(row.outputUSDPerM, rate.OutputUSDPerMillion) &&
		optionalRateEqual(row.cacheReadUSDPerM, rate.CacheReadUSDPerMillion) &&
		optionalRateEqual(row.cacheWriteUSDPerM, rate.CacheWriteUSDPerMillion)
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
							Kind        string `json:"kind"`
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
		sawBuiltIn := false
		for _, edge := range parsed.Data.GenerativeModels.Edges {
			if strings.EqualFold(edge.Node.Kind, phoenixModelKindBuiltIn) {
				sawBuiltIn = true
				continue
			}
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
				case p.TokenType == phoenixTokenTypeCacheRead && p.Kind == phoenixTokenKindPrompt:
					v := p.CostPerMillionTokens
					row.cacheReadUSDPerM = &v
				case p.TokenType == phoenixTokenTypeCacheWrite && p.Kind == phoenixTokenKindPrompt:
					v := p.CostPerMillionTokens
					row.cacheWriteUSDPerM = &v
				}
			}
			out = append(out, row)
		}
		if sawBuiltIn || !parsed.Data.GenerativeModels.PageInfo.HasNextPage {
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
	resp, err := s.doGraphQL(ctx, req)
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
	if err := phoenixGraphQLBodyError(body); err != nil {
		return nil, err
	}
	return body, nil
}

// doGraphQL sends one GraphQL POST through outbound retry (Phoenix can still be
// coming up when models warmup runs). No circuit breaker: a local sidecar boot
// lag must not open a 30s breaker that skips the rest of the allow list.
func (s *phoenixHostPriceSync) doGraphQL(ctx context.Context, req *http.Request) (*http.Response, error) {
	if s.policies != nil {
		return s.policies.Do(ctx, outbound.DepPhoenix, s.client, req)
	}
	return outbound.Do(ctx, outbound.DepPhoenix, s.client, req)
}

func phoenixGraphQLBodyError(body []byte) error {
	var parsed struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil
	}
	if len(parsed.Errors) == 0 || strings.TrimSpace(parsed.Errors[0].Message) == "" {
		return nil
	}
	return fmt.Errorf("phoenix graphql: %s", parsed.Errors[0].Message)
}

func (h modelsHandler) syncHostPricesOne(ctx context.Context, b config.BackendDef, down string, listJSON []byte) {
	if h.priceSync == nil || len(listJSON) == 0 || down == "" || !backendHostPriceSyncEnabled(b.ID) {
		return
	}
	kind := hostPriceKindFor(b)
	if kind == "" {
		return
	}
	syncCtx, cancel := hostPriceSyncContext(ctx)
	defer cancel()
	if err := h.priceSync.SyncAllowListed(syncCtx, b.ID, kind, []string{down}, listJSON); err != nil {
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
	syncCtx, cancel := hostPriceSyncContext(ctx)
	defer cancel()
	if err := h.priceSync.SyncAllowListed(syncCtx, b.ID, kind, allow, listJSON); err != nil {
		h.log.Warn("polypus: phoenix host price sync failed", "backend", b.ID, "err", err)
	}
}

// hostPriceSyncContext is a 30s GraphQL budget that survives the models-pass
// deadline. A canceled parent (serve shutdown) still fails closed.
func hostPriceSyncContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return ctx, func() {}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), phoenixHostPriceSyncTimeout)
}
