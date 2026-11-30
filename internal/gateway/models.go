package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/behaviorengineering/polypus/internal/gateway/router"
	"github.com/behaviorengineering/polypus/internal/statefile"

	"github.com/behaviorengineering/polypus/internal/clients/openaicompat"
	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/observability"
)

const (
	modelsListTimeout = 5 * time.Second
)

// openaiModel is the OpenAI Models API object (list + retrieve).
type openaiModel struct {
	ID      string        `json:"id"`
	Object  string        `json:"object"`
	Created int64         `json:"created"`
	OwnedBy string        `json:"owned_by"`
	Pricing *modelPricing `json:"pricing,omitempty"`
}

type openaiModelList struct {
	Object string        `json:"object"`
	Data   []openaiModel `json:"data"`
}

type modelsInventoryCache struct {
	mu       sync.Mutex
	byKey    map[string]modelsCacheEntry
	listJSON map[string][]byte
	dirty    bool // put since the last flush.
	ttl      time.Duration
	path     string
	now      func() time.Time
	log      *slog.Logger
	// writeMu orders disk writes, so an older snapshot never lands after a newer one.
	writeMu sync.Mutex
}

type modelsCacheEntry struct {
	At     time.Time     `json:"at"`
	Models []openaiModel `json:"models"`
}

// newModelsInventoryCache builds the cache and loads its disk copy. now stamps and
// expires entries; it is the gateway clock. Panics if log or now is nil.
func newModelsInventoryCache(log *slog.Logger, ttl time.Duration, now func() time.Time) *modelsInventoryCache {
	if log == nil || now == nil {
		panic("gateway: newModelsInventoryCache needs a logger and a clock")
	}
	path, err := config.ResolveModelsInventoryCachePath()
	if err != nil {
		// The disk cache is optional: run memory-only and say why.
		log.Warn("polypus: models inventory disk cache disabled", "err", err)
		path = ""
	}
	c := &modelsInventoryCache{
		log:   log,
		byKey: make(map[string]modelsCacheEntry),
		ttl:   ttl,
		path:  path,
		now:   now,
	}
	c.loadDisk()
	return c
}

func (c *modelsInventoryCache) loadDisk() {
	if c == nil || c.path == "" {
		return
	}
	raw, err := os.ReadFile(c.path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.log.Warn("polypus: models inventory cache unreadable; starting empty", "path", c.path, "err", err)
		}
		return
	}
	var disk map[string]modelsCacheEntry
	if err := json.Unmarshal(raw, &disk); err != nil {
		c.log.Warn("polypus: models inventory cache corrupt; starting empty", "path", c.path, "err", err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range disk {
		c.byKey[k] = v
	}
}

// flush writes the cache to disk when something was put since the last flush. It
// marshals a snapshot under the lock and writes outside it, so lookups are not
// held up by disk I/O. The cache is best effort: a failed write is logged and the
// in-memory entries stay.
func (c *modelsInventoryCache) flush() {
	if c == nil || c.path == "" {
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return
	}
	raw, err := json.MarshalIndent(c.byKey, "", "  ")
	c.dirty = false
	c.mu.Unlock()
	if err == nil {
		err = statefile.WriteAtomic(c.path, raw, 0o600)
	}
	if err != nil {
		c.log.Warn("polypus: models inventory cache not saved", "path", c.path, "err", err)
	}
}

func (c *modelsInventoryCache) get(key string) ([]openaiModel, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byKey[key]
	if !ok || len(e.Models) == 0 {
		return nil, false
	}
	if c.now().Sub(e.At) > c.ttl {
		return nil, false
	}
	out := make([]openaiModel, len(e.Models))
	copy(out, e.Models)
	return out, true
}

func (c *modelsInventoryCache) putListJSON(key string, raw []byte) {
	if c == nil || key == "" || len(raw) == 0 {
		return
	}
	c.mu.Lock()
	if c.listJSON == nil {
		c.listJSON = make(map[string][]byte)
	}
	c.listJSON[key] = append([]byte(nil), raw...)
	c.mu.Unlock()
}

func (c *modelsInventoryCache) getListJSON(key string) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	raw, ok := c.listJSON[key]
	c.mu.Unlock()
	if !ok || len(raw) == 0 {
		return nil, false
	}
	return append([]byte(nil), raw...), true
}

func (c *modelsInventoryCache) put(key string, models []openaiModel) {
	if c == nil || len(models) == 0 {
		return
	}
	c.mu.Lock()
	c.byKey[key] = modelsCacheEntry{At: c.now(), Models: append([]openaiModel(nil), models...)}
	c.dirty = true
	c.mu.Unlock()
}

func inventoryView(r *http.Request) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("view")))
	if v == "inventory" {
		return true
	}
	return r.URL.Query().Get("inventory") == "1"
}

func (h modelsHandler) serveModelsList(w http.ResponseWriter, r *http.Request) {
	h.serveModelsListForSurface(surfaceOpenAI, w, r)
}

func (h modelsHandler) serveModelsListForSurface(surface modelSurface, w http.ResponseWriter, r *http.Request) {
	cfg := h.registry.Config()
	if surface == surfaceSystemOne && !systemOneAPIEnabled(cfg) {
		h.writeAPINotConfigured(w)
		return
	}
	all := h.collectModels(r.Context(), r.Header.Get("Authorization"), inventoryView(r))
	models := modelsForSurface(cfg, all, surface)
	if surface == surfaceOpenAI {
		setOpenAIModelsCanonicalLink(w)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.writeJSON(w, http.StatusOK, openaiModelList{
		Object: objectList,
		Data:   models,
	})
}

func (rs responder) writeAPINotConfigured(w http.ResponseWriter) {
	rs.writeJSON(w, http.StatusNotFound, openaiErrorBody{Error: openaiError{
		Message: "SystemOne API is not configured on this gateway",
		Type:    errTypeInvalidRequest,
		Code:    codeAPINotConfigured,
	}})
}

func (h modelsHandler) serveModelRetrieve(w http.ResponseWriter, r *http.Request) {
	h.serveModelRetrieveForSurface(surfaceOpenAI, pathModelsPrefix, w, r)
}

func (h modelsHandler) serveModelRetrieveForSurface(surface modelSurface, pathPrefix string, w http.ResponseWriter, r *http.Request) {
	cfg := h.registry.Config()
	if surface == surfaceSystemOne && !systemOneAPIEnabled(cfg) {
		h.writeAPINotConfigured(w)
		return
	}
	rawID := strings.TrimPrefix(r.URL.Path, pathPrefix)
	rawID = strings.Trim(rawID, "/")
	if rawID == "" {
		h.writeNotFound(w)
		return
	}
	id, err := url.PathUnescape(rawID)
	if err != nil {
		h.writeHandlerError(w, r, derrors.Wrap(err, derrors.CodeInvalid, "gateway.serveModelRetrieve", "invalid model id"))
		return
	}
	id = strings.TrimSpace(id)
	asInventory := inventoryView(r)
	all := h.collectModelsForRetrieve(r.Context(), r.Header.Get("Authorization"), asInventory, surface, id)
	if m, ok := lookupModelForSurface(cfg, all, surface, id); ok {
		if surface == surfaceOpenAI {
			setOpenAIModelsCanonicalLink(w)
		}
		h.writeJSON(w, http.StatusOK, m)
		return
	}
	h.writeJSON(w, http.StatusNotFound, openaiErrorBody{Error: openaiError{
		Message: fmt.Sprintf("The model `%s` does not exist", id),
		Type:    errTypeInvalidRequest,
		Param:   keyModel,
		Code:    codeModelNotFound,
	}})
}

// collectModelsForRetrieve loads catalog data for a single model id when not in
// inventory view: only the backend the id names, when it names one.
func (h modelsHandler) collectModelsForRetrieve(ctx context.Context, inboundAuth string, asInventory bool, surface modelSurface, targetID string) []openaiModel {
	if asInventory {
		return h.collectModels(ctx, inboundAuth, asInventory)
	}
	targetID = strings.TrimSpace(targetID)
	cfg := h.registry.Config()
	catalog := routerCatalogModels(cfg)
	for _, m := range catalog {
		if m.ID == targetID {
			return catalog
		}
	}
	backendID := retrieveBackend(cfg, surface, targetID)
	if backendID == "" {
		return h.collectModels(ctx, inboundAuth, false)
	}
	b, ok := cfg.Backends[backendID]
	if !ok {
		return h.collectModels(ctx, inboundAuth, false)
	}
	ctx, cancel := withModelsBudget(ctx, cfg)
	defer cancel()
	results := []backendInventory{{backend: backendID, models: h.inventoryForBackend(ctx, inboundAuth, b)}}
	h.cache.flush()
	byID := mergeBackendInventories(cfg, false, results)
	mergeSeedModels(cfg, false, []string{backendID}, byID, seedModelsFromEnv(cfg))
	return finalizeModelList(catalog, byID)
}

// retrieveBackend is the one backend a retrieve of publicID needs to list, or ""
// when it needs the whole list. A backend prefix names it on either surface. On
// the SystemOne surface a bare id belongs to the SystemOne backend; on the OpenAI
// surface a bare id is a default backend's alias, so it is looked up in the same
// full list GET /v1/models serves.
func retrieveBackend(cfg config.RouterConfig, surface modelSurface, publicID string) string {
	if prefix, _, ok := strings.Cut(publicID, "/"); ok && prefix != "" {
		if _, configured := cfg.Backends[prefix]; configured {
			return prefix
		}
	}
	if surface != surfaceSystemOne {
		return ""
	}
	backendID, _ := backendAndDownstreamForPublicID(cfg, publicID)
	return backendID
}

// tracedProbeClient carries the model-list and health probes: no client Timeout
// (the caller's ctx deadline bounds each call) and a client span per request.
var tracedProbeClient = &http.Client{Transport: observability.WrapTransport(http.DefaultTransport)}

// withModelsBudget bounds one models pass: the gateway sets the budget here, once,
// so the catalog hops below never invent one. A sooner caller deadline still wins.
func withModelsBudget(ctx context.Context, cfg config.RouterConfig) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, modelsWarmupTimeout(cfg))
}

// backendFetch returns one backend's model list: inventoryForBackend (cache first)
// on the request path, refreshBackend (live) for warm-up and the periodic refresh.
type backendFetch func(ctx context.Context, inboundAuth string, b config.BackendDef) []openaiModel

// collectModels lists every backend's models for a request, from the inventory
// cache where it can. inboundAuth is the caller's Authorization header, which only
// local backends without their own credential get.
func (h modelsHandler) collectModels(ctx context.Context, inboundAuth string, asInventory bool) []openaiModel {
	return h.collectModelsWith(ctx, inboundAuth, asInventory, h.inventoryForBackend)
}

// collectModelsWith lists every backend's models in parallel through fetch.
func (h modelsHandler) collectModelsWith(ctx context.Context, inboundAuth string, asInventory bool, fetch backendFetch) []openaiModel {
	// One config snapshot for the budget and the backend list, so an admin allow
	// that swaps the registry mid-pass cannot mix two configs.
	cfg := h.registry.Config()
	ctx, cancel := withModelsBudget(ctx, cfg)
	defer cancel()
	ids := cfg.BackendIDs()

	var catalog []openaiModel
	if !asInventory {
		catalog = routerCatalogModels(cfg)
	}

	results := make([]backendInventory, len(ids))
	var wg sync.WaitGroup
	for i, backendID := range ids {
		b, ok := cfg.Backends[backendID]
		if !ok {
			continue
		}
		wg.Add(1)
		go func(i int, backendID string, b config.BackendDef) {
			defer wg.Done()
			results[i] = backendInventory{backend: backendID, models: fetch(ctx, inboundAuth, b)}
		}(i, backendID, b)
	}
	wg.Wait()
	// One disk write per pass, not one per backend.
	h.cache.flush()

	byID := mergeBackendInventories(cfg, asInventory, results)
	mergeSeedModels(cfg, asInventory, ids, byID, seedModelsFromEnv(cfg))
	return finalizeModelList(catalog, byID)
}

// inventoryForBackend is b's model list for a request. The list is the approved
// catalogue: warm-up, the periodic refresh and an admin allow keep the cache
// current, so a request serves the cache and dials only a backend with no entry yet.
func (h modelsHandler) inventoryForBackend(ctx context.Context, inboundAuth string, b config.BackendDef) []openaiModel {
	if !syncsModels(b) {
		return mergeEnabledSyntheticMissing(b, nil)
	}
	if cached, ok := h.cache.get(b.ID); ok {
		return cached
	}
	return h.refreshBackend(ctx, inboundAuth, b)
}

// syncsModels reports whether b's model list comes from the backend. With sync off
// the list is the configured allow entries only.
func syncsModels(b config.BackendDef) bool {
	return b.Models == nil || b.Models.ShouldSync()
}

// refreshBackend fetches b's model list live and writes it to the cache. When the
// fetch fails it falls back to the cached list, then to the configured seeds.
func (h modelsHandler) refreshBackend(ctx context.Context, inboundAuth string, b config.BackendDef) []openaiModel {
	if !syncsModels(b) {
		return mergeEnabledSyntheticMissing(b, nil)
	}
	if client, ok, err := h.liveCatalogClient(b); ok {
		if err != nil {
			h.log.Warn("polypus: models catalog client failed", "backend", b.ID, "err", err)
			return h.liveOrCached(b, nil, nil)
		}
		return h.liveOrCached(b, h.catalogInventory(ctx, b, client), nil)
	}
	live := h.fetchBackendModelsProtected(ctx, inboundAuth, b)
	if isOpenRouterHost(b.BaseURL) {
		live = h.mergeOpenRouterDecisionModels(ctx, inboundAuth, b, live)
	}
	// No catalog and no cache: the configured seeds.
	return h.liveOrCached(b, live, seedModelsForBackend(h.registry.Config(), b.ID))
}

// liveOrCached returns the live list (and caches it), else the last cached list,
// else fallback. Live and fallback lists gain the enabled synthetic models.
func (h modelsHandler) liveOrCached(b config.BackendDef, live, fallback []openaiModel) []openaiModel {
	if len(live) > 0 {
		live = mergeEnabledSyntheticMissing(b, live)
		h.cache.put(b.ID, live)
		return live
	}
	if cached, ok := h.cache.get(b.ID); ok {
		return cached
	}
	return mergeEnabledSyntheticMissing(b, fallback)
}

func syntheticModels(backendID string, allow []string) []openaiModel {
	ids := config.SyntheticAllowModels(backendID, allow)
	out := make([]openaiModel, 0, len(ids))
	for _, id := range ids {
		out = append(out, openaiModel{
			ID:      id,
			Object:  objectModel,
			Created: 0,
			OwnedBy: backendID,
		})
	}
	return out
}

func (h modelsHandler) fetchBackendModelsProtected(ctx context.Context, inboundAuth string, b config.BackendDef) []openaiModel {
	var out []openaiModel
	if execErr := h.upstreams.Execute(ctx, b.ID, func() error {
		models, err := h.fetchBackendModels(ctx, inboundAuth, b)
		if err != nil {
			return err
		}
		out = models
		return nil
	}); execErr != nil {
		h.log.Warn("polypus: models catalog fetch failed", "backend", b.ID, "err", execErr)
	}
	return out
}

// mergeOpenRouterDecisionModels adds OpenRouter's decision models to live. The
// fetch runs under the backend's breaker, like the list fetch to the same host.
func (h modelsHandler) mergeOpenRouterDecisionModels(ctx context.Context, inboundAuth string, b config.BackendDef, live []openaiModel) []openaiModel {
	var decisions []openaiModel
	err := h.upstreams.Execute(ctx, b.ID, func() error {
		var fetchErr error
		decisions, fetchErr = h.fetchBackendModelsAtURL(ctx, inboundAuth, b, openRouterModelsListURL(b.BaseURL, "decisions"), false)
		return fetchErr
	})
	if err != nil {
		h.log.Warn("polypus: openrouter decision models fetch failed", "backend", b.ID, "err", err)
		return live
	}
	if len(decisions) == 0 {
		return live
	}
	seen := make(map[string]struct{}, len(live)+len(decisions))
	out := append([]openaiModel(nil), live...)
	for _, m := range live {
		seen[m.ID] = struct{}{}
	}
	for _, m := range decisions {
		if _, ok := seen[m.ID]; ok {
			continue
		}
		seen[m.ID] = struct{}{}
		out = append(out, m)
	}
	return out
}

func openRouterModelsListURL(base string, modality string) string {
	return withOutputModalities(openAIModelsURL(base), modality)
}

func (h modelsHandler) fetchBackendModelsAtURL(ctx context.Context, inboundAuth string, b config.BackendDef, target string, syncPrices bool) ([]openaiModel, error) {
	const op = "gateway.fetchBackendModels"
	// A remote backend gets its own credential or nothing: the caller's
	// Authorization header never leaves for a third-party provider.
	auth, err := bearerAuthHeader(b)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeNotReady), op, "backend credential").
			With("backend", b.ID)
	}
	if auth == "" && !b.Remote {
		auth = inboundAuth
	}
	// ctx carries the models pass budget (withModelsBudget); the client fails closed
	// without a deadline.
	models, raw, err := h.compat.ListModels(ctx, target, auth)
	if err != nil {
		return nil, gatewayErr(err, op, "list").With("backend", b.ID)
	}
	out := attachHostPricing(b, publicModels(models, b.ID), raw)
	if syncPrices && len(raw) > 0 {
		h.cache.putListJSON(b.ID, raw)
		h.syncHostPrices(ctx, b, raw)
	}
	return out, nil
}

func (h modelsHandler) fetchBackendModels(ctx context.Context, inboundAuth string, b config.BackendDef) ([]openaiModel, error) {
	return h.fetchBackendModelsAtURL(ctx, inboundAuth, b, openAIModelsListURL(b.BaseURL), backendHostPriceSyncEnabled(b.ID))
}

// publicModels turns a backend's model list into public ids under the backend.
func publicModels(models []openaicompat.Model, backendID string) []openaiModel {
	out := make([]openaiModel, 0, len(models))
	for _, m := range models {
		out = append(out, openaiModel{
			ID:      prefixModelID(backendID, m.ID),
			Object:  objectModel,
			Created: m.Created,
			OwnedBy: firstNonEmpty(m.OwnedBy, backendID),
		})
	}
	return out
}

// isOpenAICompatAPIRoot reports whether base already ends at the OpenAI API root
// (/v1 or DeepInfra-style /v1/openai), so callers should join /models or
// /chat/completions without inserting another /v1.
func isOpenAICompatAPIRoot(base string) bool {
	b := strings.ToLower(strings.TrimRight(strings.TrimSpace(base), "/"))
	if strings.HasSuffix(b, "/v1/openai") {
		return true
	}
	return strings.HasSuffix(b, "/v1")
}

// openAIModelsURL joins base (with or without trailing /v1 or /v1/openai) to the OpenAI models path.
func openAIModelsURL(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if isOpenAICompatAPIRoot(base) {
		return base + "/models"
	}
	return base + "/v1/models"
}

// baseURLHostIs reports whether base's host is domain or a subdomain of it.
func baseURLHostIs(base, domain string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// isOpenRouterHost reports whether base URL targets OpenRouter's API host.
func isOpenRouterHost(base string) bool {
	return baseURLHostIs(base, "openrouter.ai")
}

// isDeepInfraHost reports whether base URL targets DeepInfra's API host.
func isDeepInfraHost(base string) bool {
	return baseURLHostIs(base, "deepinfra.com")
}

// deepInfraModelsListURL is GET /v1/openai/models on the DeepInfra origin.
// Chat uses POST /v1/openai/chat/completions; inventory does not follow a
// chat base that omits /openai (https://api.deepinfra.com/v1 → /v1/models).
func deepInfraModelsListURL(base string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return openAIModelsURL(base)
	}
	u.Path = "/v1/openai/models"
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// openAIModelsListURL is the upstream models list URL, including OpenRouter modality query
// and the DeepInfra OpenAI-compat catalog path.
func openAIModelsListURL(base string) string {
	if isDeepInfraHost(base) {
		return deepInfraModelsListURL(base)
	}
	target := openAIModelsURL(base)
	if !isOpenRouterHost(base) {
		return target
	}
	return withOutputModalities(target, "all")
}

// withOutputModalities sets OpenRouter's output_modalities query on a models URL.
func withOutputModalities(target, modality string) string {
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	q := u.Query()
	q.Set("output_modalities", modality)
	u.RawQuery = q.Encode()
	return u.String()
}

func prefixModelID(backendID, modelID string) string {
	backendID = strings.TrimSpace(backendID)
	modelID = strings.TrimSpace(modelID)
	if backendID == "" {
		return modelID
	}
	if strings.HasPrefix(modelID, backendID+"/") {
		return modelID
	}
	return backendID + "/" + modelID
}

func seedModelsFromEnv(cfg config.RouterConfig) []openaiModel {
	var out []openaiModel
	seen := make(map[string]struct{})
	add := func(backendID, modelID string) {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" || backendID == "" {
			return
		}
		id := prefixModelID(backendID, modelID)
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, openaiModel{
			ID:      id,
			Object:  objectModel,
			Created: 0,
			OwnedBy: backendID,
		})
		if isDefaultBackend(cfg, backendID) {
			if _, ok := seen[modelID]; !ok {
				seen[modelID] = struct{}{}
				out = append(out, openaiModel{
					ID:      modelID,
					Object:  objectModel,
					Created: 0,
					OwnedBy: backendID,
				})
			}
		}
	}
	add(cfg.EffectiveTTSBackend(), cfg.DefaultTTSModel)
	add(cfg.EffectiveSTTBackend(), cfg.DefaultSTTModel)
	return out
}

func seedModelsForBackend(cfg config.RouterConfig, backendID string) []openaiModel {
	var out []openaiModel
	for _, m := range seedModelsFromEnv(cfg) {
		if m.OwnedBy == backendID || strings.HasPrefix(m.ID, backendID+"/") {
			out = append(out, m)
		}
	}
	return out
}

func isDefaultBackend(cfg config.RouterConfig, backendID string) bool {
	return backendID == cfg.EffectiveTTSBackend() ||
		backendID == cfg.EffectiveSTTBackend() ||
		backendID == cfg.EffectiveChatBackend() ||
		backendID == cfg.EffectiveVisionBackend() ||
		backendID == cfg.EffectiveEmbedBackend() ||
		backendID == cfg.EffectiveProxyBackend() ||
		backendID == cfg.EffectiveSystemOneBackend()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func (rs responder) writeModelNotAllowed(w http.ResponseWriter, model string) {
	rs.writeJSON(w, http.StatusBadRequest, openaiErrorBody{Error: openaiError{
		Message: fmt.Sprintf("The model `%s` is not enabled on this gateway (models.allow)", model),
		Type:    errTypeInvalidRequest,
		Param:   keyModel,
		Code:    codeModelNotAllowed,
	}})
}

// ensureModelAllowed is the models.allow gate. It fails closed: with a backend id
// the config does not hold nothing is allowed, and the caller answers with the
// not-allowed error.
func ensureModelAllowed(reg *router.Registry, backendID, model string) bool {
	b, ok := reg.Config().Backends[backendID]
	if !ok {
		return false
	}
	return b.IsModelAllowed(model)
}

// ensureSystemOneAllowed is the SystemOne gate (models.systemone_allow for a
// systemone backend, models.allow otherwise). It fails closed like
// ensureModelAllowed.
func ensureSystemOneAllowed(reg *router.Registry, backendID, publicModel, downstream string) bool {
	b, ok := reg.Config().Backends[backendID]
	if !ok {
		return false
	}
	if !b.HasCapability(config.CapSystemOne) {
		return ensureModelAllowed(reg, backendID, publicModel)
	}
	down := strings.TrimSpace(downstream)
	if down == "" {
		down = config.NormalizeDownstream(backendID, publicModel)
	}
	return b.IsSystemOneDownstream(down)
}
