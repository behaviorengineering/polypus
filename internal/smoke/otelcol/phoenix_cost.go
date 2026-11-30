package otelcol

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/hostprices"
	"go.opentelemetry.io/otel/attribute"
)

const (
	openaiCostSmokeModel        = "gpt-4o"
	openaiCostSmokeProvider     = "openai"
	customCostSmokeProvider     = "polypus-smoke"
	customCostSmokePrefix       = "cf_local/@cf/polypus-cost-smoke-"
	hostPriceSmokeProvider      = "cf_local"
	hostPriceSmokeKind          = "cloudflare"
	hostPriceSmokePrefix        = "@cf/polypus/host-price-smoke-"
	hostPriceSmokePromptUSD     = 1000.0
	hostPriceSmokeCompletionUSD = 2000.0
	hostPriceSmokeJSONPrice     = "price"
	smokePromptTokens           = int64(10)
	smokeCompletionTokens       = int64(5)
	smokeTotalTokens            = int64(15)
	customPromptUSDPerMTok      = 1_000_000.0
	customCompletionUSDPerMTok  = 2_000_000.0
	// phoenixModelStoreRefresh is one tick past Phoenix GenerativeModelStore's
	// default 5s CostModelLookup refresh. createModel writes the DB row at
	// once; ingest still prices from the previous cache, and that cost is
	// never recalculated.
	phoenixModelStoreRefresh = 6 * time.Second
)

// provePhoenixCost is the operator proof for Phoenix Settings → Models: seed a
// custom namePattern via GraphQL createModel, upsert one host-synced Cloudflare
// slug the way inventory warmup does, export matching LLM spans plus a
// LiteLLM-priced leaf, then wait until each trace has costSummary > 0.
func provePhoenixCost(ctx context.Context, opts CollectorOptions) error {
	suffix, err := smokeModelSuffix()
	if err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, opRunCollector, "phoenix cost model suffix")
	}
	customModel := customCostSmokePrefix + suffix
	if err := phoenixCreateModel(ctx, opts, phoenixCreateModelInput{
		Name:        "polypus-cost-smoke-" + suffix,
		Provider:    customCostSmokeProvider,
		NamePattern: "^" + regexp.QuoteMeta(customModel) + "$",
		Costs: []phoenixTokenPriceInput{
			{TokenType: "input", Kind: "PROMPT", CostPerMillionTokens: customPromptUSDPerMTok},
			{TokenType: "output", Kind: "COMPLETION", CostPerMillionTokens: customCompletionUSDPerMTok},
		},
	}); err != nil {
		return derrors.Wrap(err, derrors.CodeUnavailable, opRunCollector, "phoenix createModel")
	}
	hostModel, err := syncHostPriceSmokeModel(ctx, opts, suffix)
	if err != nil {
		return err
	}
	if err := sleepContext(ctx, phoenixModelStoreRefresh); err != nil {
		return derrors.Wrap(err, contextCodeOr(ctx, derrors.CodeTimeout), opRunCollector, "context ended before phoenix cost was confirmed")
	}

	openaiTrace, err := exportLLMCostSpan(ctx, opts.OTLPEndpoint, "polypus-local-collector-smoke-cost-openai", openaiCostSmokeModel, openaiCostSmokeProvider)
	if err != nil {
		return derrors.Wrap(err, contextCodeOr(ctx, derrors.CodeUnavailable), opRunCollector, "otlp openai cost export")
	}
	customTrace, err := exportLLMCostSpan(ctx, opts.OTLPEndpoint, "polypus-local-collector-smoke-cost-custom", customModel, customCostSmokeProvider)
	if err != nil {
		return derrors.Wrap(err, contextCodeOr(ctx, derrors.CodeUnavailable), opRunCollector, "otlp custom cost export")
	}
	hostTrace, err := exportLLMCostSpan(ctx, opts.OTLPEndpoint, "polypus-local-collector-smoke-cost-host", hostModel, hostPriceSmokeProvider)
	if err != nil {
		return derrors.Wrap(err, contextCodeOr(ctx, derrors.CodeUnavailable), opRunCollector, "otlp host cost export")
	}
	opts.Logger.Info("collector smoke: phoenix cost export ok",
		"custom_trace_id", customTrace, "openai_trace_id", openaiTrace, "host_trace_id", hostTrace,
		"custom_model", customModel, "host_model", hostModel)

	if err := waitProbe(ctx, opts.PollInterval, func() error {
		nextCustom, nextHost, err := probePhoenixCost(ctx, opts, customTrace, openaiTrace, customModel, hostTrace, hostModel)
		if nextCustom != "" {
			customTrace = nextCustom
			opts.Logger.Info("collector smoke: re-exported custom cost span", "custom_trace_id", customTrace)
		}
		if nextHost != "" {
			hostTrace = nextHost
			opts.Logger.Info("collector smoke: re-exported host cost span", "host_trace_id", hostTrace)
		}
		return err
	}, "phoenix cost not confirmed before the deadline", "context ended before phoenix cost was confirmed"); err != nil {
		return err
	}
	opts.Logger.Info("collector smoke: phoenix cost ok",
		"custom_trace_id", customTrace, "openai_trace_id", openaiTrace, "host_trace_id", hostTrace)
	return nil
}

// syncHostPriceSmokeModel upserts a unique Cloudflare slug through the gateway
// host-price path. The LLM span uses that downstream id because Bifrost children
// (the spans that carry token counts) set llm.model_name to it, and Phoenix
// namePattern is the quoted downstream slug.
func syncHostPriceSmokeModel(ctx context.Context, opts CollectorOptions, suffix string) (string, error) {
	hostModel := hostPriceSmokePrefix + suffix
	listJSON, err := hostPriceSmokeListJSON(hostModel)
	if err != nil {
		return "", derrors.Wrap(err, derrors.CodeInternal, opRunCollector, "host price fixture")
	}
	httpClient := opts.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if err := (hostprices.Config{
		BaseURL:    opts.PhoenixBaseURL,
		APIKey:     opts.PhoenixAPIKey,
		Logger:     log,
		HTTPClient: httpClient,
		Policies:   opts.Policies,
	}).ApplyList(ctx, hostPriceSmokeProvider, hostPriceSmokeKind, []string{hostModel}, listJSON); err != nil {
		return "", derrors.Wrap(err, derrors.CodeUnavailable, opRunCollector, "phoenix host price sync")
	}
	return hostModel, nil
}

func hostPriceSmokeListJSON(downstream string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"result": []map[string]any{{
			"name": downstream,
			"properties": []map[string]any{{
				"property_id": hostPriceSmokeJSONPrice,
				"value": []map[string]any{
					{"unit": "per M input tokens", hostPriceSmokeJSONPrice: hostPriceSmokePromptUSD},
					{"unit": "per M output tokens", hostPriceSmokeJSONPrice: hostPriceSmokeCompletionUSD},
				},
			}},
		}},
	})
}

// probePhoenixCost returns replacement custom and host trace ids when a leaf was
// ingested unpriced (Phoenix priced from a stale model cache).
func probePhoenixCost(ctx context.Context, opts CollectorOptions, customTrace, openaiTrace, customModel, hostTrace, hostModel string) (string, string, error) {
	var nextCustom, nextHost string
	var errs []error

	custom, err := phoenixTraceCostGraphQL(ctx, opts, customTrace)
	if err != nil {
		return "", "", fmt.Errorf("custom leaf: %w", err)
	}
	if customNeedsReexport(custom) {
		next, expErr := exportLLMCostSpan(ctx, opts.OTLPEndpoint, "polypus-local-collector-smoke-cost-custom",
			customModel, customCostSmokeProvider)
		if expErr != nil {
			return "", "", fmt.Errorf("custom leaf re-export: %w", expErr)
		}
		nextCustom = next
		errs = append(errs, fmt.Errorf("phoenix cost: custom leaf ingested before model store refresh"))
	} else if err := costProbeError("custom leaf", custom); err != nil {
		errs = append(errs, err)
	}

	host, err := phoenixTraceCostGraphQL(ctx, opts, hostTrace)
	if err != nil {
		errs = append(errs, fmt.Errorf("host leaf: %w", err))
	} else if customNeedsReexport(host) {
		next, expErr := exportLLMCostSpan(ctx, opts.OTLPEndpoint, "polypus-local-collector-smoke-cost-host",
			hostModel, hostPriceSmokeProvider)
		if expErr != nil {
			return nextCustom, "", fmt.Errorf("host leaf re-export: %w", expErr)
		}
		nextHost = next
		errs = append(errs, fmt.Errorf("phoenix cost: host leaf ingested before model store refresh"))
	} else if err := costProbeError("host leaf", host); err != nil {
		errs = append(errs, err)
	}

	openai, err := phoenixTraceCostGraphQL(ctx, opts, openaiTrace)
	if err != nil {
		errs = append(errs, fmt.Errorf("openai leaf: %w", err))
	} else if err := costProbeError("openai leaf", openai); err != nil {
		errs = append(errs, err)
	}
	return nextCustom, nextHost, errors.Join(errs...)
}

func customNeedsReexport(got phoenixTraceCost) bool {
	return got.traceFound && !got.priced && (got.promptTokens > 0 || got.completionTokens > 0)
}

func costProbeError(leaf string, got phoenixTraceCost) error {
	if !got.traceFound {
		return fmt.Errorf("phoenix cost: %s not ingested", leaf)
	}
	if got.priced {
		return nil
	}
	if got.promptTokens == 0 && got.completionTokens == 0 {
		return fmt.Errorf("phoenix cost: %s missing token counts", leaf)
	}
	return fmt.Errorf("phoenix cost: %s tokens present but cost is 0", leaf)
}

func exportLLMCostSpan(ctx context.Context, endpoint, spanName, model, provider string) (string, error) {
	traceID, err := exportCollectorSpan(ctx, endpoint, spanName, llmCostSpanAttrs(model, provider)...)
	if err != nil {
		return "", err
	}
	return normalizeTraceIDHex(traceID)
}

func llmCostSpanAttrs(model, provider string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("openinference.span.kind", "LLM"),
		attribute.String("llm.model_name", model),
		attribute.String("llm.provider", provider),
		attribute.Int64("llm.token_count.prompt", smokePromptTokens),
		attribute.Int64("llm.token_count.completion", smokeCompletionTokens),
		attribute.Int64("llm.token_count.total", smokeTotalTokens),
		attribute.String("smoke.probe", "phoenix_cost"),
	}
}

func smokeModelSuffix() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
