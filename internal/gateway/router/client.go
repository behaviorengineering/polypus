// Package router is the gateway's Bifrost seam: it resolves a public model id to a
// backend and downstream model, registers every backend (and the optional Switchyard
// hop) with Bifrost, and sends chat, embeddings, speech, SystemOne decisions and
// Claude Message Batches through it, mapping provider errors to domain codes.
package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/cloudflare"
	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/observability"
	"github.com/behaviorengineering/polypus/internal/ratelimit"
	"github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Error field keys the router sets. The status key is ratelimit.FieldStatus, which
// upstream reads to attribute a dial failure.
const (
	fieldBackend  = "backend"
	fieldModel    = "model"
	fieldProvider = "provider"
	fieldType     = "type"
)

// msgRequestFailed is the error message when the provider gave none.
const msgRequestFailed = "request failed"

// Call is one request to a backend through Bifrost.
type Call struct {
	BackendID string
	// Model is the model id the backend receives.
	Model string
	// Body is the OpenAI-shaped request body.
	Body []byte
	// Timeout bounds a non-stream call; streams ignore it (the client's cancel and
	// the gateway's idle limit bound them). A non-stream call with no Timeout needs a
	// deadline on its context, or it fails closed.
	Timeout time.Duration
	// OnResponseHeader, when set, receives the provider's response headers once the
	// provider has answered: after a non-stream call succeeds, or when a stream has
	// opened and before its first chunk is sent. It is not called on failure.
	OnResponseHeader func(http.Header)
}

// responseHeader hands the provider's response headers to the call's hook, if any.
func (call Call) responseHeader(bctx *schemas.BifrostContext) {
	if call.OnResponseHeader == nil {
		return
	}
	if h := bifrostProviderHeader(bctx); h != nil {
		call.OnResponseHeader(h)
	}
}

// Client wraps Bifrost for Polypus multi-backend routing (speech, chat, embed).
type Client struct {
	bf               *bifrost.Bifrost
	reg              *Registry
	cfSpeechPluginOn bool
	bfTracer         *observability.BifrostOTelTracer
	// switchyard is whether NewClient registered the Switchyard provider; it is
	// read from the environment once, so routing and registration always agree.
	switchyard bool
}

// CloudflareClientGet returns the Cloudflare client for a backend; the gateway passes
// its cloudflare.Clients.Get so the speech plugin shares its cache.
type CloudflareClientGet func(config.BackendDef) (*cloudflare.Client, error)

// NewClient validates backends and initializes Bifrost under ctx, the caller's
// startup context: Bifrost's own lifetime derives from it, so a cancelled start
// stops it. WithLogger is required: the plugins log through the gateway's logger,
// never the process default. WithCloudflareClientGet is required when cfg has a
// Cloudflare backend: the router never builds its own Cloudflare client cache, with
// its own clock and environment reads.
func NewClient(ctx context.Context, cfg config.RouterConfig, opts ...ClientOption) (*Client, error) {
	if ctx == nil {
		return nil, derrors.New(derrors.CodeInvalid, "router.NewClient", "context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeCanceled, "router.NewClient", "startup context done")
	}
	var co clientOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&co)
		}
	}
	if co.logger == nil {
		return nil, derrors.New(derrors.CodeInvalid, "router.NewClient", "logger is required (WithLogger)")
	}
	reg, err := NewRegistry(cfg)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeInvalid), "router.NewClient", "registry")
	}
	acct := newAccount(cfg)
	var plugins []schemas.LLMPlugin
	if hasCloudflareBackend(cfg) {
		if co.cfGet == nil {
			return nil, derrors.New(derrors.CodeInvalid, "router.NewClient", "a Cloudflare backend needs WithCloudflareClientGet")
		}
		lookup := func(provider string) (config.BackendDef, bool) {
			return reg.Backend(provider)
		}
		plugins = append(plugins, cloudflare.NewRunSpeechPlugin(lookup, cloudflare.ClientGet(co.cfGet), co.logger))
	}
	bfTracer := observability.NewBifrostOTelTracer()
	bf, err := bifrost.Init(ctx, schemas.BifrostConfig{
		Account:    acct,
		LLMPlugins: plugins,
		Tracer:     bfTracer,
	})
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, "router.NewClient", "bifrost init")
	}
	return &Client{bf: bf, reg: reg, cfSpeechPluginOn: len(plugins) > 0, bfTracer: bfTracer, switchyard: acct.hasSwitchyard()}, nil
}

func hasCloudflareBackend(cfg config.RouterConfig) bool {
	for _, b := range cfg.Backends {
		if b.IsCloudflareExtension() {
			return true
		}
	}
	return false
}

type clientOptions struct {
	cfGet  CloudflareClientGet
	logger *slog.Logger
}

// ClientOption configures NewClient.
type ClientOption func(*clientOptions)

// WithCloudflareClientGet injects the Cloudflare client getter the speech plugin
// uses. NewClient requires it when the config has a Cloudflare backend.
func WithCloudflareClientGet(fn CloudflareClientGet) ClientOption {
	return func(o *clientOptions) {
		o.cfGet = fn
	}
}

// WithLogger sets the logger Polypus's Bifrost plugins write to. NewClient requires
// it. Panics if l is nil.
func WithLogger(l *slog.Logger) ClientOption {
	if l == nil {
		panic("router: WithLogger(nil)")
	}
	return func(o *clientOptions) {
		o.logger = l
	}
}

// Close shuts down the Bifrost client.
func (c *Client) Close() {
	if c == nil {
		return
	}
	if c.bf != nil {
		c.bf.Shutdown()
	}
	if c.bfTracer != nil {
		c.bfTracer.Stop()
	}
}

// SetUsageRecorder injects the token overlay hook on the Bifrost tracer. Nil is safe.
func (c *Client) SetUsageRecorder(r observability.UsageRecorder) {
	if c == nil || c.bfTracer == nil {
		return
	}
	c.bfTracer.SetUsageRecorder(r)
}

// Registry returns the routing table.
func (c *Client) Registry() *Registry {
	if c == nil {
		return nil
	}
	return c.reg
}

// UsesBifrost reports whether leaf dials (or the Switchyard hop) for backendID
// should go through Bifrost. Cloudflare TTS/STT also enter Bifrost; a plugin
// short-circuits them onto extension /ai/run. The Switchyard answer is the one
// NewClient registered with Bifrost, not a fresh read of the environment.
func (c *Client) UsesBifrost(backendID string) bool {
	if c == nil || c.reg == nil {
		return false
	}
	if backendID == ProviderSwitchyard {
		return c.switchyard
	}
	_, ok := c.reg.Backend(backendID)
	return ok
}

// bifrostContext is the Bifrost context for one call under parent, bounded by
// timeout when it is positive. The caller MUST call the returned cancel when the call
// is done (a stream: when its goroutine exits): Bifrost runs a watcher goroutine and
// timer per context, and a stream producer blocks until the context ends. Values
// such as the provider response headers stay readable after cancel.
func (c *Client) bifrostContext(parent context.Context, timeout time.Duration, useRaw bool) (*schemas.BifrostContext, context.CancelFunc) {
	deadline := schemas.NoDeadline
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	bctx := schemas.NewBifrostContext(parent, deadline)
	if useRaw {
		bctx.SetValue(schemas.BifrostContextKeyUseRawRequestBody, true)
	}
	// The request's own trace and parent span ride on its context, so the shared
	// tracer never has to guess which request a Bifrost span belongs to.
	if sc := trace.SpanFromContext(parent).SpanContext(); sc.IsValid() {
		bctx.SetValue(schemas.BifrostContextKeyTraceID, sc.TraceID().String())
		bctx.SetValue(schemas.BifrostContextKeyParentSpanID, sc.SpanID().String())
	}
	return bctx, bctx.Cancel
}

// withSwitchyardTrace sends the request's W3C trace context to Switchyard, Polypus's
// own router process, so its spans join the gateway's trace. Third-party providers
// get no trace headers.
func withSwitchyardTrace(bctx *schemas.BifrostContext, parent context.Context, backendID string) {
	if backendID != ProviderSwitchyard {
		return
	}
	carrier := propagation.HeaderCarrier(http.Header{})
	otel.GetTextMapPropagator().Inject(parent, carrier)
	if len(carrier) == 0 {
		return
	}
	bctx.SetValue(schemas.BifrostContextKeyExtraHeaders, map[string][]string(carrier))
}

func (c *Client) bifrostUseRawChatBody(backendID string) bool {
	if c == nil || c.reg == nil {
		return true
	}
	b, ok := c.reg.Backend(backendID)
	if !ok {
		return true
	}
	return !b.IsGeminiExtension() && !b.IsAnthropicExtension()
}

// bifrostChatRequest is the Bifrost chat request for call (its backend, model and
// OpenAI body) with its parsed messages. useRaw sends the body as is.
func bifrostChatRequest(call Call, messages []schemas.ChatMessage, useRaw bool) (*schemas.BifrostChatRequest, error) {
	req := &schemas.BifrostChatRequest{
		Provider: schemas.ModelProvider(call.BackendID),
		Model:    call.Model,
		Input:    messages,
	}
	if useRaw {
		req.RawRequestBody = call.Body
		return req, nil
	}
	params, err := chatParamsFromOpenAIBody(call.Body)
	if err != nil {
		return nil, err
	}
	req.Params = params
	return req, nil
}

// chatBody merges OpenRouter extra_body for this model into the chat JSON.
// It returns the body unchanged when the backend is missing or has no pin.
func (c *Client) chatBody(backendID, model string, body []byte) ([]byte, error) {
	if c == nil || c.reg == nil {
		return body, nil
	}
	b, ok := c.reg.Backend(backendID)
	if !ok {
		return body, nil
	}
	return mergeOpenRouterExtraBody(b, model, body)
}

// applyAutoPromptCache adds a top-level ephemeral cache_control (the 5-minute lifetime)
// when the backend turns automatic caching on and the client sent no cache_control.
func (c *Client) applyAutoPromptCache(backendID string, body []byte, req *schemas.BifrostChatRequest) {
	if c == nil || c.reg == nil {
		return
	}
	b, ok := c.reg.Backend(backendID)
	if !ok {
		return
	}
	withAutoPromptCache(b, body, req)
}

func withAutoPromptCache(b config.BackendDef, body []byte, req *schemas.BifrostChatRequest) {
	if req == nil || req.RawRequestBody != nil || !b.AutoPromptCache() {
		return
	}
	// A quoted key cannot appear unescaped inside a JSON string value, so this
	// matches only a real cache_control field, at any depth (tools, system, messages).
	if bytes.Contains(body, []byte(`"cache_control"`)) {
		return
	}
	if req.Params == nil {
		req.Params = &schemas.ChatParameters{}
	}
	req.Params.CacheControl = &schemas.CacheControl{Type: schemas.CacheControlTypeEphemeral}
}

// chatParamsFromOpenAIBody reads every chat parameter Bifrost models (tools,
// tool_choice, sampling, stop, response_format, stream_options, top-level
// cache_control and reasoning) so native providers such as Gemini receive them.
// Legacy max_tokens maps to MaxCompletionTokens when max_completion_tokens is absent.
// Returns nil when the body sets no parameters.
func chatParamsFromOpenAIBody(body []byte) (*schemas.ChatParameters, error) {
	params := &schemas.ChatParameters{}
	if err := json.Unmarshal(body, params); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInvalid, "router.chatParamsFromOpenAIBody", "parse chat params")
	}
	var legacy struct {
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(body, &legacy); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInvalid, "router.chatParamsFromOpenAIBody", "parse max_tokens")
	}
	if params.MaxCompletionTokens == nil && legacy.MaxTokens > 0 {
		n := legacy.MaxTokens
		params.MaxCompletionTokens = &n
	}
	if reflect.DeepEqual(*params, schemas.ChatParameters{}) {
		return nil, nil
	}
	return params, nil
}

// ChatCompletionRaw sends an OpenAI-shaped chat body via Bifrost (non-streaming).
func (c *Client) ChatCompletionRaw(ctx context.Context, call Call) ([]byte, error) {
	backendID, model, body, timeout := call.BackendID, call.Model, call.Body, call.Timeout
	if c == nil || c.bf == nil {
		return nil, derrors.New(derrors.CodeNotReady, "router.ChatCompletionRaw", "bifrost not configured")
	}
	if err := requireCallBound(ctx, timeout, "router.ChatCompletionRaw"); err != nil {
		return nil, err
	}
	messages, err := parseChatMessages("router.ChatCompletionRaw", body)
	if err != nil {
		return nil, err
	}
	body, err = c.chatBody(backendID, model, body)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInvalid, "router.ChatCompletionRaw", "openrouter extra_body")
	}
	call.Body = body
	useRaw := c.bifrostUseRawChatBody(backendID)
	bctx, cancel := c.bifrostContext(ctx, timeout, useRaw)
	defer cancel()
	withSwitchyardTrace(bctx, ctx, backendID)
	chatReq, err := bifrostChatRequest(call, messages, useRaw)
	if err != nil {
		return nil, err
	}
	c.applyAutoPromptCache(backendID, body, chatReq)
	resp, berr := c.bf.ChatCompletionRequest(bctx, chatReq)
	if berr != nil {
		return nil, c.chatBifrostErr(backendID, berr, bifrostProviderHeader(bctx))
	}
	if resp == nil {
		return nil, derrors.New(derrors.CodeUnavailable, "router.ChatCompletionRaw", "empty chat response from backend").
			With(fieldBackend, backendID).
			With(fieldModel, model)
	}
	call.responseHeader(bctx)
	out, err := json.Marshal(resp)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, "router.ChatCompletionRaw", "marshal chat response")
	}
	return out, nil
}

// ChatCompletionStreamRaw streams OpenAI-shaped chat via Bifrost.
// Each channel value is one JSON chat.completion.chunk object (not SSE-framed).
// The channel is closed when the stream ends; streamErr receives at most one terminal error.
func (c *Client) ChatCompletionStreamRaw(ctx context.Context, call Call) (<-chan ChatStreamChunk, <-chan error, error) {
	backendID, model, body := call.BackendID, call.Model, call.Body
	if c == nil || c.bf == nil {
		return nil, nil, derrors.New(derrors.CodeNotReady, "router.ChatCompletionStreamRaw", "bifrost not configured")
	}
	if ctx == nil {
		// Bifrost would stand in Background for a nil parent, and the producer below
		// would then panic on ctx.Done() where no handler can recover it.
		return nil, nil, derrors.New(derrors.CodeInvalid, "router.ChatCompletionStreamRaw", "context is required")
	}
	messages, err := parseChatMessages("router.ChatCompletionStreamRaw", body)
	if err != nil {
		return nil, nil, err
	}
	body, err = c.chatBody(backendID, model, body)
	if err != nil {
		return nil, nil, derrors.Wrap(err, derrors.CodeInvalid, "router.ChatCompletionStreamRaw", "openrouter extra_body")
	}
	call.Body = body
	useRaw := c.bifrostUseRawChatBody(backendID)
	chatReq, err := bifrostChatRequest(call, messages, useRaw)
	if err != nil {
		return nil, nil, err
	}
	c.applyAutoPromptCache(backendID, body, chatReq)
	// Streams use client cancel only (no Bifrost wall-clock deadline), matching hop
	// timeout rules on the HTTP proxy path; the gateway's idle limit bounds a stall.
	bctx, cancel := c.bifrostContext(ctx, 0, useRaw)
	withSwitchyardTrace(bctx, ctx, backendID)
	stream, berr := c.bf.ChatCompletionStreamRequest(bctx, chatReq)
	if berr != nil {
		cancel()
		return nil, nil, c.chatBifrostErr(backendID, berr, bifrostProviderHeader(bctx))
	}
	// The stream is open, so the provider's response headers are on bctx.
	call.responseHeader(bctx)
	out := make(chan ChatStreamChunk, 16)
	errCh := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(errCh)
		// Runs first: an early return releases Bifrost's producer, which would
		// otherwise block on the next chunk until the request context ends.
		defer cancel()
		for chunk := range stream {
			if chunk == nil {
				continue
			}
			if chunk.BifrostError != nil {
				errCh <- c.chatBifrostErr(backendID, chunk.BifrostError, bifrostProviderHeader(bctx))
				return
			}
			if chunk.BifrostChatResponse == nil {
				continue
			}
			item, err := chatStreamChunkFromResponse(chunk.BifrostChatResponse)
			if err != nil {
				errCh <- derrors.Wrap(err, derrors.CodeInternal, "router.ChatCompletionStreamRaw", "marshal stream chunk")
				return
			}
			select {
			case <-ctx.Done():
				errCh <- derrors.Wrap(ctx.Err(), contextCode(ctx.Err()), "router.ChatCompletionStreamRaw", "context done")
				return
			case out <- item:
			}
		}
	}()
	return out, errCh, nil
}

// EmbeddingRaw sends an OpenAI-shaped embeddings body via Bifrost.
func (c *Client) EmbeddingRaw(ctx context.Context, call Call) ([]byte, error) {
	backendID, model, body, timeout := call.BackendID, call.Model, call.Body, call.Timeout
	if c == nil || c.bf == nil {
		return nil, derrors.New(derrors.CodeNotReady, "router.EmbeddingRaw", "bifrost not configured")
	}
	if err := requireCallBound(ctx, timeout, "router.EmbeddingRaw"); err != nil {
		return nil, err
	}
	input, err := parseEmbeddingInputItems(body)
	if err != nil {
		return nil, err
	}
	bctx, cancel := c.bifrostContext(ctx, timeout, true)
	defer cancel()
	resp, berr := c.bf.EmbeddingRequest(bctx, &schemas.BifrostEmbeddingRequest{
		Provider:       schemas.ModelProvider(backendID),
		Model:          model,
		Input:          input,
		RawRequestBody: body,
	})
	if berr != nil {
		return nil, c.mapBifrostErr(backendID, berr, bifrostProviderHeader(bctx))
	}
	if resp == nil {
		return nil, derrors.New(derrors.CodeUnavailable, "router.EmbeddingRaw", "empty embedding response from backend").
			With(fieldBackend, backendID).
			With(fieldModel, model)
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, "router.EmbeddingRaw", "marshal embedding response")
	}
	return out, nil
}

func parseEmbeddingInputItems(body []byte) ([]schemas.EmbeddingInputItem, error) {
	var envelope struct {
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInvalid, "router.parseEmbeddingInputItems", "parse embedding body")
	}
	if len(envelope.Input) == 0 || string(envelope.Input) == "null" {
		return nil, derrors.New(derrors.CodeInvalid, "router.parseEmbeddingInputItems", "input required")
	}
	var text string
	if err := json.Unmarshal(envelope.Input, &text); err == nil {
		return []schemas.EmbeddingInputItem{{
			Content: schemas.EmbeddingContent{{
				Type: schemas.EmbeddingContentPartTypeText,
				Text: &text,
			}},
		}}, nil
	}
	var texts []string
	if err := json.Unmarshal(envelope.Input, &texts); err == nil {
		out := make([]schemas.EmbeddingInputItem, len(texts))
		for i := range texts {
			out[i] = schemas.EmbeddingInputItem{
				Content: schemas.EmbeddingContent{{
					Type: schemas.EmbeddingContentPartTypeText,
					Text: &texts[i],
				}},
			}
		}
		return out, nil
	}
	return nil, derrors.New(derrors.CodeInvalid, "router.parseEmbeddingInputItems", "input must be string or string array")
}

// SpeechRequest is a normalized OpenAI TTS request.
type SpeechRequest struct {
	Model          string
	Input          string
	Voice          string
	ResponseFormat string
	Speed          *float64
}

// TranscriptionRequest is a normalized OpenAI STT request.
type TranscriptionRequest struct {
	Model          string
	Audio          []byte
	Filename       string
	ResponseFormat string
	Language       string
}

// Synthesize runs TTS via the resolved backend.
func (c *Client) Synthesize(ctx context.Context, req SpeechRequest) ([]byte, error) {
	if c == nil || c.bf == nil || c.reg == nil {
		return nil, derrors.New(derrors.CodeNotReady, "router.Synthesize", "bifrost not configured")
	}
	if strings.TrimSpace(req.Input) == "" {
		return nil, derrors.New(derrors.CodeInvalid, "router.Synthesize", "input required")
	}
	provider, model, err := c.speechTarget(speechKind{
		op: "router.Synthesize", what: "tts", resolve: c.reg.ResolveTTS, defaultModel: c.reg.Config().DefaultTTSModel,
	}, req.Model)
	if err != nil {
		return nil, err
	}
	params := &schemas.SpeechParameters{}
	if f := strings.TrimSpace(req.ResponseFormat); f != "" {
		params.ResponseFormat = f
	}
	if v := strings.TrimSpace(req.Voice); v != "" {
		params.VoiceConfig = &schemas.SpeechVoiceInput{Voice: schemas.Ptr(v)}
	}
	if req.Speed != nil {
		params.Speed = req.Speed
	}
	if err := requireDeadline(ctx, "router.Synthesize"); err != nil {
		return nil, err
	}
	bctx, cancel := c.bifrostContext(ctx, 0, false)
	defer cancel()
	resp, berr := c.bf.SpeechRequest(bctx, &schemas.BifrostSpeechRequest{
		Provider: provider,
		Model:    model,
		Input:    &schemas.SpeechInput{Input: req.Input},
		Params:   params,
	})
	if berr != nil {
		return nil, c.mapBifrostErr(string(provider), berr, bifrostProviderHeader(bctx))
	}
	if resp == nil || len(resp.Audio) == 0 {
		return nil, derrors.New(derrors.CodeUnavailable, "router.Synthesize", "empty speech audio from backend")
	}
	return resp.Audio, nil
}

// Transcribe runs STT via the resolved backend.
func (c *Client) Transcribe(ctx context.Context, req TranscriptionRequest) ([]byte, string, error) {
	if c == nil || c.bf == nil || c.reg == nil {
		return nil, "", derrors.New(derrors.CodeNotReady, "router.Transcribe", "bifrost not configured")
	}
	if len(req.Audio) == 0 {
		return nil, "", derrors.New(derrors.CodeInvalid, "router.Transcribe", "audio file required")
	}
	provider, model, err := c.speechTarget(speechKind{
		op: "router.Transcribe", what: "stt", resolve: c.reg.ResolveSTT, defaultModel: c.reg.Config().DefaultSTTModel,
	}, req.Model)
	if err != nil {
		return nil, "", err
	}
	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = "audio.wav"
	}
	format := strings.TrimSpace(req.ResponseFormat)
	if format == "" {
		format = "json"
	}
	params := &schemas.TranscriptionParameters{
		ResponseFormat: schemas.Ptr(format),
	}
	if lang := strings.TrimSpace(req.Language); lang != "" {
		params.Language = schemas.Ptr(lang)
	}
	if err := requireDeadline(ctx, "router.Transcribe"); err != nil {
		return nil, "", err
	}
	bctx, cancel := c.bifrostContext(ctx, 0, false)
	defer cancel()
	resp, berr := c.bf.TranscriptionRequest(bctx, &schemas.BifrostTranscriptionRequest{
		Provider: provider,
		Model:    model,
		Input: &schemas.TranscriptionInput{
			File:     req.Audio,
			Filename: filename,
		},
		Params: params,
	})
	if berr != nil {
		return nil, "", c.mapBifrostErr(string(provider), berr, bifrostProviderHeader(bctx))
	}
	if resp == nil {
		return nil, "", derrors.New(derrors.CodeUnavailable, "router.Transcribe", "empty transcription from backend")
	}
	if schemas.IsPlainTextTranscriptionFormat(resp.ResponseFormat) {
		return []byte(resp.Text), "text/plain; charset=utf-8", nil
	}
	body, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: resp.Text})
	if err != nil {
		return nil, "", derrors.Wrap(err, derrors.CodeInternal, "router.Transcribe", "encode json")
	}
	return body, "application/json", nil
}

// speechResolver is Registry.ResolveTTS or Registry.ResolveSTT.
type speechResolver func(model string) (schemas.ModelProvider, string, error)

// speechKind is what is fixed per speech call: the caller's op, what it is ("tts"
// or "stt"), its resolver and the config's default model.
type speechKind struct {
	op, what     string
	resolve      speechResolver
	defaultModel string
}

// speechTarget resolves the backend and model of a speech call of kind k. A resolve
// error keeps its own code: a missing default backend stays CodeNotReady and a bad
// request CodeInvalid. The model is the routed downstream id, else the config
// default, else the requested model as given.
func (c *Client) speechTarget(k speechKind, requested string) (schemas.ModelProvider, string, error) {
	backendID, downstream, err := k.resolve(requested)
	if err != nil {
		return "", "", derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeNotFound), k.op, "resolve "+k.what)
	}
	if _, ok := c.reg.Backend(string(backendID)); !ok {
		return "", "", derrors.New(derrors.CodeNotFound, k.op, "backend not found").
			With(fieldBackend, string(backendID))
	}
	model := downstream
	if model == "" {
		model = k.defaultModel
	}
	if model == "" {
		model = strings.TrimSpace(requested)
	}
	return backendID, model, nil
}

// requireDeadline fails closed when ctx carries no deadline: the gateway handler
// sets the speech hop budget, and a leaf never invents one.
func requireDeadline(ctx context.Context, op string) error {
	if ctx == nil {
		return derrors.New(derrors.CodeInvalid, op, "context is required")
	}
	if _, ok := ctx.Deadline(); !ok {
		return derrors.New(derrors.CodeFailedPrecondition, op, "context deadline required")
	}
	return nil
}

// contextCode maps a context error to its domain code: a deadline is CodeTimeout,
// a cancel is CodeCanceled.
func contextCode(err error) derrors.Code {
	if errors.Is(err, context.DeadlineExceeded) {
		return derrors.CodeTimeout
	}
	return derrors.CodeCanceled
}

// requireCallBound fails closed when a non-stream call has neither a timeout nor a
// context deadline, so it never falls back to Bifrost's default request timeout.
func requireCallBound(ctx context.Context, timeout time.Duration, op string) error {
	if timeout > 0 && ctx != nil {
		return nil
	}
	return requireDeadline(ctx, op)
}

func bifrostProviderHeader(bctx *schemas.BifrostContext) http.Header {
	if bctx == nil {
		return nil
	}
	raw, ok := bctx.Value(schemas.BifrostContextKeyProviderResponseHeaders).(map[string]string)
	if !ok || len(raw) == 0 {
		return nil
	}
	h := make(http.Header, len(raw))
	for k, v := range raw {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			continue
		}
		h.Add(k, v)
	}
	return h
}

// chatBifrostErr maps a chat error from Bifrost. Anthropic backends get the fallback-route
// classification first, and Switchyard its own; every other backend keeps bifrostErr.
func (c *Client) chatBifrostErr(backendID string, berr *schemas.BifrostError, header http.Header) error {
	if backendID == ProviderSwitchyard {
		if err := switchyardChatErr(berr); err != nil {
			return err
		}
	}
	if c != nil && c.reg != nil {
		if b, ok := c.reg.Backend(backendID); ok && b.IsAnthropicExtension() {
			if err := anthropicChatErr(berr); err != nil {
				return err
			}
		}
	}
	return c.mapBifrostErr(backendID, berr, header)
}

// anthropicChatErr classifies Claude refusals for fallback routes. Out of credit and
// overloaded become CodeNotReady (HTTP 503), which Switchyard treats as unavailable and
// falls back on at once. Any other 4xx except 429 keeps a caller-visible 4xx code, so it
// neither falls back nor trips the breaker. Returns nil to defer to bifrostErr.
func anthropicChatErr(berr *schemas.BifrostError) error {
	if berr == nil {
		return nil
	}
	status, errType, msg := 0, "", providerMessage(berr)
	if berr.StatusCode != nil {
		status = *berr.StatusCode
	}
	if berr.Error != nil && berr.Error.Type != nil {
		errType = strings.TrimSpace(*berr.Error.Type)
	}
	var code derrors.Code
	switch {
	case anthropicOutOfCredit(status, errType, msg), status == anthropicOverloadedStatus, errType == "overloaded_error":
		code = derrors.CodeNotReady
	case status == http.StatusTooManyRequests || status < 400 || status >= 500:
		return nil
	default:
		code = clientErrorCode(status)
	}
	out := providerRefusal(berr, code, "router.anthropic", status)
	if errType != "" {
		out = out.With(fieldType, errType)
	}
	return out
}

// switchyardChatErr classifies a Switchyard 4xx other than 429. Switchyard has already
// tried its fallbacks, so the 4xx is its answer about the request: it reaches the
// caller as a 4xx and does not count against the Switchyard breaker. Returns nil to
// defer to bifrostErr (429 with its Retry-After, 5xx, transport failures).
func switchyardChatErr(berr *schemas.BifrostError) error {
	if berr == nil || berr.StatusCode == nil {
		return nil
	}
	status := *berr.StatusCode
	if status < 400 || status >= 500 || status == http.StatusTooManyRequests {
		return nil
	}
	return providerRefusal(berr, clientErrorCode(status), "router.switchyard", status)
}

// providerMessage is the provider's own error message, or msgRequestFailed.
func providerMessage(berr *schemas.BifrostError) string {
	if berr != nil && berr.Error != nil {
		if m := strings.TrimSpace(berr.Error.Message); m != "" {
			return m
		}
	}
	return msgRequestFailed
}

// providerRefusal builds the domain error for a classified provider refusal. The
// provider's error stays in the chain, so errors.Is, errors.As and derrors.Field
// still reach it.
func providerRefusal(berr *schemas.BifrostError, code derrors.Code, op string, status int) *derrors.Error {
	var cause error
	if berr.Error != nil {
		cause = berr.Error.Error
	}
	return derrors.Wrap(cause, code, op, providerMessage(berr)).With(ratelimit.FieldStatus, strconv.Itoa(status))
}

// anthropicOverloadedStatus is Anthropic's non-standard overloaded status.
const anthropicOverloadedStatus = 529

// anthropicOutOfCredit reports a billing refusal: 402 billing_error, or a 400 whose
// message says the credit balance is too low.
func anthropicOutOfCredit(status int, errType, msg string) bool {
	if status == http.StatusPaymentRequired || errType == "billing_error" {
		return true
	}
	return status == http.StatusBadRequest && strings.Contains(strings.ToLower(msg), "credit balance")
}

// refusalCode is the domain code for a provider's 4xx answer. A code the provider (or
// a plugin) already set wins. A spent budget or credit becomes CodeNotReady (HTTP
// 503), as Anthropic's out-of-credit does, so Switchyard falls back at once and the
// caller sees the backend cannot serve now rather than a fault in its request.
// Any other 4xx maps through clientErrorCode.
func refusalCode(berr *schemas.BifrostError, status int) derrors.Code {
	if berr != nil && berr.Error != nil && berr.Error.Error != nil {
		var de *derrors.Error
		if errors.As(berr.Error.Error, &de) {
			return de.Code()
		}
	}
	if billingRefusal(status, providerMessage(berr)) {
		return derrors.CodeNotReady
	}
	return clientErrorCode(status)
}

// billingRefusal reports a provider refusing for money rather than for the request:
// 402 Payment Required, or a 400 or 403 whose message names a budget or credit limit
// (OpenRouter answers a spent weekly budget with 403 "Budget limit exceeded").
func billingRefusal(status int, msg string) bool {
	if status == http.StatusPaymentRequired {
		return true
	}
	if status != http.StatusBadRequest && status != http.StatusForbidden {
		return false
	}
	m := strings.ToLower(msg)
	for _, hint := range []string{"budget limit", "credit balance", "insufficient credit", "out of credit"} {
		if strings.Contains(m, hint) {
			return true
		}
	}
	return false
}

// clientErrorCode maps an upstream 4xx to the closest domain code (HTTPStatus maps it back).
func clientErrorCode(status int) derrors.Code {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return derrors.CodeUnauthorized
	case http.StatusNotFound:
		return derrors.CodeNotFound
	case http.StatusConflict:
		return derrors.CodeConflict
	default:
		return derrors.CodeInvalid
	}
}

// mapBifrostErr maps a Bifrost error for backendID, or for the provider the error
// names when backendID is empty (Polypus registers each backend as its own provider).
// Cloudflare throttle codes are read only for a Cloudflare backend.
func (c *Client) mapBifrostErr(backendID string, berr *schemas.BifrostError, header http.Header) error {
	if backendID == "" && berr != nil {
		backendID = string(berr.ExtraFields.RoutingInfo.Provider)
	}
	isCloudflare := false
	if c != nil && c.reg != nil {
		if b, ok := c.reg.Backend(backendID); ok {
			isCloudflare = b.IsCloudflareExtension()
		}
	}
	return bifrostErr(berr, header, isCloudflare)
}

// bifrostErr maps a Bifrost error to a domain error. isCloudflare says whether the
// backend is Cloudflare, whose throttle codes can arrive without a 429.
func bifrostErr(berr *schemas.BifrostError, header http.Header, isCloudflare bool) error {
	if berr == nil {
		return derrors.New(derrors.CodeInternal, "router.bifrost", "bifrost error")
	}
	status := 0
	if berr.StatusCode != nil {
		status = *berr.StatusCode
	}
	msg := msgRequestFailed
	if berr.Error != nil && strings.TrimSpace(berr.Error.Message) != "" {
		msg = strings.TrimSpace(berr.Error.Message)
	}
	hints := []string{msg}
	if berr.Error != nil && berr.Error.Code != nil {
		hints = append(hints, strings.TrimSpace(*berr.Error.Code))
	}
	provider := string(berr.ExtraFields.RoutingInfo.Provider)
	classify := ratelimit.ClassifyStatus
	if isCloudflare {
		classify = ratelimit.Classify
	}
	if rl, ok := classify("router.bifrost", status, header, bifrostRawBody(berr), hints...); ok {
		// The rate limit comes first, so its fields (status, Retry-After) win; the
		// provider's own error stays reachable behind it.
		var cause error = rl
		if berr.Error != nil && berr.Error.Error != nil {
			cause = errors.Join(rl, berr.Error.Error)
		}
		return derrors.Wrap(cause, derrors.CodeRateLimited, "router.bifrost", "provider rate limited").With(fieldProvider, provider)
	}
	if status >= 400 && status < 500 && status != http.StatusTooManyRequests {
		// The provider answered and refused: that is not an outage, so it keeps a
		// caller-visible code instead of 502 unavailable.
		return providerRefusal(berr, refusalCode(berr, status), "router.bifrost", status).With(fieldProvider, provider)
	}
	if berr.Error != nil && berr.Error.Error != nil {
		// Keep a domain code the provider (or a plugin) already set, such as a
		// rate limit or invalid input; otherwise the provider failed.
		out := derrors.Wrap(berr.Error.Error, derrors.CodeOr(berr.Error.Error, derrors.CodeUnavailable), "router.bifrost", "provider call")
		if status > 0 {
			out = out.With(ratelimit.FieldStatus, strconv.Itoa(status))
		}
		return out
	}
	out := derrors.New(derrors.CodeUnavailable, "router.bifrost", msg)
	if status > 0 {
		out = out.With(ratelimit.FieldStatus, strconv.Itoa(status))
	}
	return out
}

// bifrostRawBody is the provider's raw error body, for rate-limit hints. A body that
// cannot be encoded gives no hints.
func bifrostRawBody(berr *schemas.BifrostError) []byte {
	if berr == nil {
		return nil
	}
	raw, err := rawProviderJSON(berr.ExtraFields.RawResponse)
	if err != nil {
		return nil
	}
	return raw
}

// rawProviderJSON is the one coercion of a Bifrost RawResponse (bytes, a string or a
// decoded value) to JSON bytes. An absent or empty response is nil.
func rawProviderJSON(raw any) ([]byte, error) {
	var out []byte
	switch v := raw.(type) {
	case nil:
		return nil, nil
	case []byte:
		out = v
	case json.RawMessage:
		out = v
	case string:
		out = []byte(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, derrors.Wrap(err, derrors.CodeInternal, "router.rawProviderJSON", "marshal raw response")
		}
		out = b
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// parseChatMessages reads the messages of an OpenAI chat body; a body without any is
// invalid input. op names the caller in the error.
func parseChatMessages(op string, body []byte) ([]schemas.ChatMessage, error) {
	var envelope struct {
		Messages []schemas.ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInvalid, op, "parse chat body")
	}
	if len(envelope.Messages) == 0 {
		return nil, derrors.New(derrors.CodeInvalid, op, "messages required")
	}
	return envelope.Messages, nil
}
