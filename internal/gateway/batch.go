package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/behaviorengineering/polypus/internal/batch"
	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/gateway/batches"
	"github.com/behaviorengineering/polypus/internal/gateway/router"
	"github.com/behaviorengineering/polypus/internal/gateway/upstream"
	"github.com/behaviorengineering/polypus/internal/observability"
)

// batchesHandler serves the Batches API.
type batchesHandler struct {
	responder
	registry   *router.Registry
	batchStore *batch.DiskStore
	batches    *batches.Service
	timeouts   config.Timeouts
}

// batchCreateMaxBody caps a create request: a small JSON object of three strings.
// The input itself is an uploaded file, capped by batchMaxInputBytes.
const batchCreateMaxBody = 64 << 10

type createBatchRequest struct {
	InputFileID      string `json:"input_file_id"`
	Endpoint         string `json:"endpoint"`
	CompletionWindow string `json:"completion_window"`
}

type batchListResponse struct {
	Object string              `json:"object"`
	Data   []batch.PublicBatch `json:"data"`
}

func (h batchesHandler) serveBatches(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.serveBatchCreate(w, r)
	case http.MethodGet:
		h.serveBatchList(w, r)
	default:
		h.writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (h batchesHandler) serveBatchByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, pathBatchesPrefix)
	path = strings.Trim(path, "/")
	if strings.HasSuffix(path, "/cancel") {
		id := strings.TrimSuffix(path, "/cancel")
		id = strings.Trim(id, "/")
		if r.Method == http.MethodPost {
			h.serveBatchCancel(w, r, id)
			return
		}
		h.writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Method != http.MethodGet {
		h.writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	h.serveBatchRetrieve(w, r, path)
}

func (h batchesHandler) serveBatchCreate(w http.ResponseWriter, r *http.Request) {
	const op = "gateway.serveBatchCreate"
	reg := h.registry
	if reg.Config().EffectiveBatchBackend() == "" {
		h.writeHandlerError(w, r, derrors.New(derrors.CodeNotReady, op, "no batch backend configured"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, batchCreateMaxBody))
	if err != nil {
		h.writeHandlerError(w, r, derrors.Wrap(err, derrors.CodeInvalid, op, "read body"))
		return
	}
	var req createBatchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		h.writeHandlerError(w, r, derrors.Wrap(err, derrors.CodeInvalid, op, "parse json"))
		return
	}
	if strings.TrimSpace(req.CompletionWindow) == "" {
		req.CompletionWindow = "24h"
	}
	inputID := strings.TrimSpace(req.InputFileID)
	if inputID == "" {
		h.writeHandlerError(w, r, derrors.New(derrors.CodeInvalid, op, "input_file_id required"))
		return
	}
	raw, err := h.batchStore.ReadFileContent(r.Context(), inputID)
	if err != nil {
		h.writeHandlerError(w, r, err)
		return
	}
	parsed, err := batch.ParseBatchJSONL(raw, req.Endpoint)
	if err != nil {
		h.writeHandlerError(w, r, err)
		return
	}
	backendID, downstream, err := reg.ResolveBatch(parsed.Model)
	if err != nil {
		h.writeHandlerError(w, r, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeInvalid), op, "resolve backend"))
		return
	}
	publicModel := parsed.Model
	if !strings.Contains(publicModel, "/") {
		publicModel = prefixModelID(backendID, downstream)
	}
	if !ensureModelAllowed(h.registry, backendID, publicModel) {
		h.writeModelNotAllowed(w, publicModel)
		return
	}
	backend, ok := reg.Backend(backendID)
	if !ok {
		h.writeHandlerError(w, r, errBackendNotFound(op, backendID))
		return
	}

	ctx, span := observability.StartLLMSpan(r.Context(), "polypus.batch.create", observability.LLMSpanAttrs{
		Model: publicModel, BackendID: backendID, BackendURL: backend.BaseURL, Downstream: downstream,
	})
	var createErr error
	defer func() { endDialSpan(span, createErr, backendID, nil) }()
	ctx, cancel := h.batchHopContext(ctx, r.Header.Get(config.TimeoutHeader), backendID)
	defer cancel()
	meta, createErr := h.batches.Create(ctx, batches.CreateRequest{
		Backend:          backend,
		PublicModel:      publicModel,
		InputFileID:      inputID,
		CompletionWindow: req.CompletionWindow,
		Job:              batches.Job{Downstream: downstream, Endpoint: req.Endpoint, Lines: parsed.Lines},
	})
	if createErr != nil {
		h.writeUpstreamDialError(w, r, dialFailure{err: createErr, upstream: backendID})
		return
	}
	h.writeJSON(w, http.StatusOK, meta.Public())
}

// batchHopContext bounds one batch call to the provider by the chat hop budget.
// timeoutHeader is the caller's requested timeout, if any.
func (h batchesHandler) batchHopContext(ctx context.Context, timeoutHeader, backendID string) (context.Context, context.CancelFunc) {
	hop := hopBudget(h.timeouts.ResolveChat(timeoutHeader, backendID, config.ChatPlain), config.DefaultTimeouts().Chat)
	configured := hopBudget(h.timeouts.ResolveChat("", backendID, config.ChatPlain), config.DefaultTimeouts().Chat)
	return context.WithTimeout(callerBudget(ctx, hop, configured), hop)
}

func (h batchesHandler) serveBatchRetrieve(w http.ResponseWriter, r *http.Request, id string) {
	meta, err := h.batchStore.GetBatch(r.Context(), id)
	if err != nil {
		h.writeHandlerError(w, r, err)
		return
	}
	backend, ok := h.registry.Backend(meta.BackendID)
	if !ok && !meta.Status.Terminal() {
		h.writeHandlerError(w, r, errBackendNotFound("gateway.serveBatchRetrieve", meta.BackendID))
		return
	}
	ctx, cancel := h.batchHopContext(r.Context(), r.Header.Get(config.TimeoutHeader), meta.BackendID)
	defer cancel()
	updated, err := h.batches.Refresh(ctx, backend, meta)
	if err != nil {
		if isBatchRefreshMiss(err) {
			trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("polypus.batch.poll_miss", true))
			h.log.Warn("polypus: batch refresh failed; returning last-known", "batch_id", meta.ID, "err", err)
			h.writeJSON(w, http.StatusOK, meta.Public())
			return
		}
		h.writeHandlerError(w, r, err)
		return
	}
	h.writeJSON(w, http.StatusOK, updated.Public())
}

func (h batchesHandler) serveBatchList(w http.ResponseWriter, r *http.Request) {
	items, err := h.batchStore.ListBatches(r.Context())
	if err != nil {
		h.writeHandlerError(w, r, err)
		return
	}
	pub := make([]batch.PublicBatch, 0, len(items))
	for _, m := range items {
		pub = append(pub, m.Public())
	}
	h.writeJSON(w, http.StatusOK, batchListResponse{Object: objectList, Data: pub})
}

func (h batchesHandler) serveBatchCancel(w http.ResponseWriter, r *http.Request, id string) {
	meta, err := h.batchStore.GetBatch(r.Context(), id)
	if err != nil {
		h.writeHandlerError(w, r, err)
		return
	}
	backend, ok := h.registry.Backend(meta.BackendID)
	if !ok {
		h.writeHandlerError(w, r, errBackendNotFound("gateway.serveBatchCancel", meta.BackendID))
		return
	}
	ctx, cancel := h.batchHopContext(r.Context(), r.Header.Get(config.TimeoutHeader), meta.BackendID)
	defer cancel()
	updated, err := h.batches.Cancel(ctx, backend, meta)
	if err != nil {
		h.writeUpstreamDialError(w, r, dialFailure{err: err, upstream: meta.BackendID})
		return
	}
	h.writeJSON(w, http.StatusOK, updated.Public())
}

// isBatchRefreshMiss reports a poll failure that should return the last-known batch
// instead of an error: the provider is unreachable, slow or rate limiting.
func isBatchRefreshMiss(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, derrors.ErrUnavailable) ||
		errors.Is(err, derrors.ErrTimeout) ||
		errors.Is(err, derrors.ErrRateLimited) {
		return true
	}
	return upstream.Unavailable(err)
}
