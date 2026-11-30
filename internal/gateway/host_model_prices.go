package gateway

import (
	"context"
	"errors"
	"log/slog"

	"github.com/behaviorengineering/polypus/internal/config"
	"github.com/behaviorengineering/polypus/internal/hostprices"
)

const (
	hostPriceBackendCFLocal    = "cf_local"
	hostPriceBackendOpenRouter = "openrouter"
	hostPriceBackendDeepInfra  = "deepinfra"
)

var hostPriceSyncBackends = map[string]struct{}{
	hostPriceBackendCFLocal:    {},
	hostPriceBackendOpenRouter: {},
	hostPriceBackendDeepInfra:  {},
}

func hostPriceKindFor(b config.BackendDef) string {
	switch {
	case b.IsCloudflareExtension():
		return hostprices.KindCloudflare
	case b.IsOpenRouter():
		return hostprices.KindOpenRouter
	case b.ID == hostPriceBackendDeepInfra || isDeepInfraHost(b.BaseURL):
		return hostprices.KindDeepInfra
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

func attachHostPricing(log *slog.Logger, b config.BackendDef, models []openaiModel, listJSON []byte) []openaiModel {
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
		rate, err := hostprices.ParseRate(kind, down, listJSON)
		if errors.Is(err, hostprices.ErrRateMiss) {
			continue
		}
		if err != nil {
			if log != nil {
				log.Warn("polypus: host price parse failed", "backend", b.ID, "model", down, "err", err)
			}
			continue
		}
		models[i].Pricing = pricingFromHostRate(rate)
	}
	return models
}

func pricingFromHostRate(rate hostprices.Rate) *modelPricing {
	return &modelPricing{
		Prompt:     rate.InputUSDPerMillion,
		Completion: rate.OutputUSDPerMillion,
		CacheRead:  rate.CacheReadUSDPerMillion,
		CacheWrite: rate.CacheWriteUSDPerMillion,
		Unit:       modelPricingUnit,
	}
}

func (h modelsHandler) applyHostPricesForBackend(b config.BackendDef, allow []string) {
	if h.priceSync == nil || !backendHostPriceSyncEnabled(b.ID) {
		return
	}
	kind := hostPriceKindFor(b)
	if kind == "" {
		return
	}
	if len(allow) == 0 {
		return
	}
	raw, ok := h.cache.getListJSON(b.ID)
	if !ok || len(raw) == 0 {
		return
	}
	parent := h.syncLife
	if parent == nil {
		return
	}
	if err := parent.Err(); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, hostprices.ActionTimeout)
	defer cancel()
	if err := h.priceSync.ApplyList(ctx, b.ID, kind, allow, raw); err != nil {
		h.log.Warn("polypus: phoenix host price sync failed", "backend", b.ID, "err", err)
	}
}

func (h modelsHandler) applyHostPricesAfterInventory() {
	if h.priceSync == nil || h.registry == nil {
		return
	}
	for _, id := range h.registry.Config().BackendIDs() {
		b, ok := h.registry.Backend(id)
		if !ok {
			continue
		}
		h.applyHostPricesForBackend(b, allowedDownstreamModels(b))
	}
}

func (h modelsHandler) applyHostPricesOne(b config.BackendDef, down string) {
	if down == "" {
		return
	}
	h.applyHostPricesForBackend(b, []string{down})
}
