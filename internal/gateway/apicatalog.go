package gateway

import (
	"net/http"
	"sort"
	"strings"

	"github.com/behaviorengineering/polypus/internal/config"
	"github.com/behaviorengineering/polypus/internal/gateway/router"
)

// modelSurface is a gateway API flavor for model catalog partitioning.
type modelSurface int

const (
	surfaceOpenAI modelSurface = iota
	surfaceSystemOne
)

// Gateway routes. The route table serves them and the API catalog and landing page
// advertise them, so each is spelled once.
const (
	pathOpenAIModels        = "/v1/apis/openai/models"
	pathSystemOneModels     = "/v1/apis/systemone/models"
	pathAPIs                = "/v1/apis"
	pathOpenAISpec          = "/v1/apis/openai/openapi.yaml"
	pathSystemOneSchema     = "/v1/apis/systemone/schema.json"
	pathFiles               = "/v1/files"
	pathFilesPrefix         = pathFiles + "/"
	pathBatches             = "/v1/batches"
	pathBatchesPrefix       = pathBatches + "/"
	pathModels              = "/v1/models"
	pathModelsPrefix        = pathModels + "/"
	pathChatCompletions     = "/v1/chat/completions"
	pathEmbeddings          = "/v1/embeddings"
	pathAudioSpeech         = "/v1/audio/speech"
	pathAudioTranscriptions = "/v1/audio/transcriptions"
	pathAudioVoices         = "/v1/audio/voices"
	pathSystemOne           = "/v1/systemone"
	pathAdminModelsAllow    = "/v1/admin/models/allow"
	pathHealth              = "/health"
	pathHealthBackends      = "/health/backends"
	pathHealthUpstreams     = "/health/upstreams"
	pathDebugFailures       = "/debug/failures/"
)

const openAIModelsCanonicalPath = pathOpenAIModels

// apiOperation describes one HTTP operation for discovery clients.
type apiOperation struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// apiCatalogEntry is one discoverable API surface on the gateway.
type apiCatalogEntry struct {
	ID         string                  `json:"id"`
	Title      string                  `json:"title"`
	Flavor     string                  `json:"flavor"`
	Models     string                  `json:"models"`
	Schema     string                  `json:"schema"`
	Operations map[string]apiOperation `json:"operations"`
}

// apiCatalog is the top-level GET /v1/apis response.
type apiCatalog struct {
	Object string            `json:"object"`
	APIs   []apiCatalogEntry `json:"apis"`
}

func buildAPICatalog(cfg config.RouterConfig) apiCatalog {
	entries := []apiCatalogEntry{openAICatalogEntry()}
	if cfg.EffectiveSystemOneBackend() != "" {
		entries = append(entries, systemOneCatalogEntry())
	}
	return apiCatalog{
		Object: "api_catalog",
		APIs:   entries,
	}
}

// apiFlavorOpenAI names the OpenAI-compatible API in the catalog.
const apiFlavorOpenAI = "openai"

// apiFlavorSystemOne names the SystemOne API in the catalog and graph series labels.
const apiFlavorSystemOne = "systemone"

func openAICatalogEntry() apiCatalogEntry {
	return apiCatalogEntry{
		ID:     apiFlavorOpenAI,
		Title:  "OpenAI-compatible",
		Flavor: apiFlavorOpenAI,
		Models: pathOpenAIModels,
		Schema: pathOpenAISpec,
		Operations: map[string]apiOperation{
			"list_models":          {Method: http.MethodGet, Path: pathOpenAIModels},
			"retrieve_model":       {Method: http.MethodGet, Path: pathOpenAIModels + "/{id}"},
			"chat_completions":     {Method: http.MethodPost, Path: pathChatCompletions},
			"embeddings":           {Method: http.MethodPost, Path: pathEmbeddings},
			"audio_speech":         {Method: http.MethodPost, Path: pathAudioSpeech},
			"audio_transcriptions": {Method: http.MethodPost, Path: pathAudioTranscriptions},
			"audio_voices":         {Method: http.MethodGet, Path: pathAudioVoices},
			"files_upload":         {Method: http.MethodPost, Path: pathFiles},
			"files_retrieve":       {Method: http.MethodGet, Path: pathFilesPrefix + "{id}"},
			"batches":              {Method: http.MethodPost, Path: pathBatches},
		},
	}
}

func systemOneCatalogEntry() apiCatalogEntry {
	return apiCatalogEntry{
		ID:     apiFlavorSystemOne,
		Title:  "SystemOne",
		Flavor: apiFlavorSystemOne,
		Models: pathSystemOneModels,
		Schema: pathSystemOneSchema,
		Operations: map[string]apiOperation{
			"list_models":    {Method: http.MethodGet, Path: pathSystemOneModels},
			"retrieve_model": {Method: http.MethodGet, Path: pathSystemOneModels + "/{id}"},
			"evaluate":       {Method: http.MethodPost, Path: pathSystemOne},
		},
	}
}

// apiCatalogHandler serves the API catalogue.
type apiCatalogHandler struct {
	responder
	registry *router.Registry
}

// serveCatalog answers GET and HEAD (the route table admits nothing else).
func (h apiCatalogHandler) serveCatalog(w http.ResponseWriter, r *http.Request) {
	cat := buildAPICatalog(h.registry.Config())
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.writeJSON(w, http.StatusOK, cat)
}

func setOpenAIModelsCanonicalLink(w http.ResponseWriter) {
	if w == nil {
		return
	}
	w.Header().Set("Link", "<"+openAIModelsCanonicalPath+">; rel=\"canonical\"")
}

// isSystemOneListedModel reports whether publicID belongs on the SystemOne model surface.
func isSystemOneListedModel(cfg config.RouterConfig, publicID string) bool {
	publicID = strings.TrimSpace(publicID)
	if publicID == "" {
		return false
	}
	if cfg.EffectiveSystemOneBackend() == "" {
		return false
	}
	backendID, down := backendAndDownstreamForPublicID(cfg, publicID)
	if backendID == "" {
		return false
	}
	b, ok := cfg.Backends[backendID]
	if !ok {
		return false
	}
	return b.IsSystemOneDownstream(down)
}

func backendAndDownstreamForPublicID(cfg config.RouterConfig, publicID string) (backendID, downstream string) {
	publicID = strings.TrimSpace(publicID)
	if i := strings.Index(publicID, "/"); i > 0 {
		prefix := publicID[:i]
		if _, ok := cfg.Backends[prefix]; ok {
			return prefix, config.NormalizeDownstream(prefix, publicID)
		}
	}
	def := cfg.EffectiveSystemOneBackend()
	if def != "" {
		return def, config.NormalizeDownstream(def, publicID)
	}
	// Sorted ids, so two SystemOne-capable backends always resolve the same way.
	for _, id := range cfg.BackendIDs() {
		if cfg.Backends[id].HasCapability(config.CapSystemOne) {
			return id, config.NormalizeDownstream(id, publicID)
		}
	}
	return "", publicID
}

func partitionModels(cfg config.RouterConfig, all []openaiModel, surface modelSurface) []openaiModel {
	out := make([]openaiModel, 0, len(all))
	for _, m := range all {
		sys := isSystemOneListedModel(cfg, m.ID)
		switch surface {
		case surfaceOpenAI:
			if !sys {
				out = append(out, m)
			}
		case surfaceSystemOne:
			if sys {
				out = append(out, m)
			}
		}
	}
	return out
}

func modelsForSurface(cfg config.RouterConfig, all []openaiModel, surface modelSurface) []openaiModel {
	part := partitionModels(cfg, all, surface)
	return dedupeModelsByBackendDownstream(cfg, part)
}

// lookupModelForSurface finds a model by public id or an equivalent default-backend alias.
func lookupModelForSurface(cfg config.RouterConfig, all []openaiModel, surface modelSurface, id string) (openaiModel, bool) {
	models := modelsForSurface(cfg, all, surface)
	wantKey := catalogModelKey(cfg, id)
	for _, m := range models {
		if m.ID == id || catalogModelKey(cfg, m.ID) == wantKey {
			return m, true
		}
	}
	return openaiModel{}, false
}

// dedupeModelsByBackendDownstream keeps one public id per backend/downstream (drops default-backend bare aliases).
func dedupeModelsByBackendDownstream(cfg config.RouterConfig, models []openaiModel) []openaiModel {
	if len(models) < 2 {
		return models
	}
	byKey := make(map[string]openaiModel, len(models))
	for _, m := range models {
		key := catalogModelKey(cfg, m.ID)
		cur, ok := byKey[key]
		if !ok || preferCatalogModelID(m.ID, cur.ID, catalogModelBackend(cfg, m.ID)) == m.ID {
			byKey[key] = m
		}
	}
	out := make([]openaiModel, 0, len(byKey))
	for _, m := range byKey {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func catalogModelBackend(cfg config.RouterConfig, publicID string) string {
	backendID, _ := backendAndDownstreamForPublicID(cfg, publicID)
	return backendID
}

func catalogModelKey(cfg config.RouterConfig, publicID string) string {
	publicID = strings.TrimSpace(publicID)
	if strings.HasPrefix(publicID, config.RouterIDPrefix) {
		return publicID
	}
	backendID, down := backendAndDownstreamForPublicID(cfg, publicID)
	backendID = strings.TrimSpace(backendID)
	down = strings.TrimSpace(down)
	if backendID == "" || down == "" {
		return publicID
	}
	return backendID + "/" + down
}

func preferCatalogModelID(a, b, backendID string) string {
	ra, rb := catalogModelIDRank(a, backendID), catalogModelIDRank(b, backendID)
	if ra < rb {
		return a
	}
	if rb < ra {
		return b
	}
	if len(a) <= len(b) {
		return a
	}
	return b
}

func catalogModelIDRank(id, backendID string) int {
	id = strings.TrimSpace(id)
	prefix := backendID + "/"
	if strings.HasPrefix(id, prefix) {
		return 0
	}
	if strings.Contains(id, "/") {
		return 2
	}
	return 1
}

func systemOneAPIEnabled(cfg config.RouterConfig) bool {
	return cfg.EffectiveSystemOneBackend() != ""
}
