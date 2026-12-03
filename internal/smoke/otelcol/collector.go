package otelcol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/behaviorengineering/polypus/internal/config"
	derrors "github.com/behaviorengineering/polypus/internal/errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/behaviorengineering/polypus/internal/outbound"
)

// CollectorOptions configures OTLP fan-out smoke against otelcol, Phoenix, and HyperDX.
// The endpoints have no built-in address: an empty OTLPEndpoint reads
// POLYPUS_OTLP_ENDPOINT then OTEL_EXPORTER_OTLP_ENDPOINT, an empty PhoenixBaseURL
// reads PHOENIX_BASE_URL and an empty HyperDXBaseURL reads HYPERDX_BASE_URL; one still
// empty after that is an error (HyperDX only when its verify runs).
type CollectorOptions struct {
	OTLPEndpoint     string
	PhoenixBaseURL   string
	PhoenixProject   string
	PhoenixAPIKey    string
	HyperDXBaseURL   string
	HyperDXAPIKey    string
	HyperDXContainer string
	PollInterval     time.Duration
	// DisableHyperDXCH turns off the ClickHouse docker-exec fallback used when
	// HyperDX HTTP search is unavailable. The zero value allows it;
	// POLYPUS_HYPERDX_CLICKHOUSE_FALLBACK set to an off word (0, false, no, off)
	// also turns it off, and a word that is not on or off is an error.
	DisableHyperDXCH bool
	// SkipHyperDXVerify skips HyperDX routing checks. HTTP verify stays on for
	// remote gateways; this flag is only for an operator who cannot reach HyperDX.
	SkipHyperDXVerify bool
	// Logger receives progress (endpoints, trace ids, probe counts). Nil discards it,
	// so the smoke never writes to the host's stdout.
	Logger *slog.Logger
	// HTTP sends the Phoenix and HyperDX probes; nil is http.DefaultClient.
	HTTP *http.Client
	// Policies retries the probes and the ClickHouse fallback; nil is the process
	// default set. Tests pass outbound.NewPoliciesWith a short backoff.
	Policies *outbound.Policies
}

// DefaultCollectorPollInterval is the delay between backend polls.
const DefaultCollectorPollInterval = 2 * time.Second

// DefaultCollectorSmokeTimeout is the collector smoke budget.
const DefaultCollectorSmokeTimeout = 90 * time.Second

var (
	errHyperDXAPIUnavailable  = errors.New("hyperdx: search API unavailable")
	errPhoenixRESTUnavailable = errors.New("phoenix: REST spans API unavailable")
)

// opRunCollector names RunCollector's errors.
const opRunCollector = "otelcol.RunCollector"

// RunCollector exports synthetic traces through otelcol and verifies Phoenix /
// HyperDX routing, then Phoenix cost on LLM hops (custom Settings → Models row,
// host-synced Cloudflare slug, and a LiteLLM-priced leaf). Its errors are typed:
// CodeInvalid for a nil context or an unset endpoint, CodeFailedPrecondition
// without a deadline, CodeUnavailable when the export fails or routing or cost
// is still wrong when the budget runs out, and CodeTimeout or CodeCanceled when
// the context ends.
func RunCollector(ctx context.Context, opts CollectorOptions) error {
	if ctx == nil {
		return derrors.New(derrors.CodeInvalid, opRunCollector, "context required")
	}
	if _, ok := ctx.Deadline(); !ok {
		return derrors.New(derrors.CodeFailedPrecondition, opRunCollector, "context deadline required")
	}
	opts, err := opts.withCollectorDefaults()
	if err != nil {
		return err
	}

	opts.Logger.Info("collector smoke", "otlp", opts.OTLPEndpoint, "phoenix", opts.PhoenixBaseURL, "hyperdx", opts.HyperDXBaseURL)

	genAITrace, plainTrace, err := exportSmokeTraces(ctx, opts)
	if err != nil {
		return derrors.Wrap(err, contextCodeOr(ctx, derrors.CodeUnavailable), opRunCollector, "otlp export")
	}
	opts.Logger.Info("collector smoke: otlp export ok", "gen_ai_trace_id", genAITrace, "plain_trace_id", plainTrace)

	if err := waitProbe(ctx, opts.PollInterval, func() error {
		return probeRouting(ctx, opts, genAITrace, plainTrace)
	}, "routing not confirmed before the deadline", "context ended before routing was confirmed"); err != nil {
		return err
	}
	opts.Logger.Info("collector smoke: routing ok", "hyperdx_verified", !opts.SkipHyperDXVerify)

	if err := provePhoenixCost(ctx, opts); err != nil {
		return err
	}
	return nil
}

// waitProbe runs probe until it returns nil, the deadline is too close for
// another interval, or ctx ends. unavailableMsg and contextMsg are the Wrap
// messages for those two exits.
func waitProbe(ctx context.Context, interval time.Duration, probe func() error, unavailableMsg, contextMsg string) error {
	deadline, _ := ctx.Deadline()
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return derrors.Wrap(errors.Join(err, lastErr), contextCodeOr(ctx, derrors.CodeTimeout), opRunCollector, contextMsg)
		}
		if lastErr = probe(); lastErr == nil {
			return nil
		}
		if time.Now().Add(interval).After(deadline) {
			return derrors.Wrap(lastErr, derrors.CodeUnavailable, opRunCollector, unavailableMsg)
		}
		if err := sleepContext(ctx, interval); err != nil {
			return derrors.Wrap(errors.Join(err, lastErr), contextCodeOr(ctx, derrors.CodeTimeout), opRunCollector, contextMsg)
		}
	}
}

// contextCodeOr is the domain code for ctx's end (CodeTimeout for a deadline,
// CodeCanceled for a cancel), or fallback while ctx is live.
func contextCodeOr(ctx context.Context, fallback derrors.Code) derrors.Code {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return derrors.CodeTimeout
	case errors.Is(ctx.Err(), context.Canceled):
		return derrors.CodeCanceled
	default:
		return fallback
	}
}

// exportSmokeTraces sends one gen_ai span and one plain span through the collector
// and returns their normalised trace ids.
func exportSmokeTraces(ctx context.Context, opts CollectorOptions) (genAI, plain string, err error) {
	genAI, err = exportCollectorSpan(ctx, opts.OTLPEndpoint, "polypus-local-collector-smoke-genai",
		attribute.String("gen_ai.system", "polypus-local-smoke"),
		attribute.String("smoke.probe", "gen_ai"),
	)
	if err != nil {
		return "", "", fmt.Errorf("collector smoke: export gen_ai span: %w", err)
	}
	plain, err = exportCollectorSpan(ctx, opts.OTLPEndpoint, "polypus-local-collector-smoke-plain",
		attribute.String("smoke.probe", "plain"),
	)
	if err != nil {
		return "", "", fmt.Errorf("collector smoke: export plain span: %w", err)
	}
	if genAI, err = normalizeTraceIDHex(genAI); err != nil {
		return "", "", fmt.Errorf("collector smoke: gen_ai trace id: %w", err)
	}
	if plain, err = normalizeTraceIDHex(plain); err != nil {
		return "", "", fmt.Errorf("collector smoke: plain trace id: %w", err)
	}
	return genAI, plain, nil
}

// probeResult is one routing check: how many spans a backend holds for a trace, and
// whether that count is what routing should produce.
type probeResult struct {
	name  string // for example "gen_ai phoenix".
	want  string // "0" or ">0".
	count int
	err   error
}

func (p probeResult) ok() bool {
	if p.err != nil {
		return false
	}
	if p.want == "0" {
		return p.count == 0
	}
	return p.count > 0
}

// probeRouting checks the collector's routing once: the gen_ai trace reaches Phoenix
// and the plain one does not, and (unless skipped) both reach HyperDX. It returns nil
// when routing is right, else what is still missing.
func probeRouting(ctx context.Context, opts CollectorOptions, genAITrace, plainTrace string) error {
	results := make([]probeResult, 0, 4)
	add := func(name, want string, count int, err error) {
		results = append(results, probeResult{name: name, want: want, count: count, err: err})
	}
	n, err := phoenixSpanCount(ctx, opts, genAITrace)
	add("gen_ai phoenix", ">0", n, err)
	n, err = phoenixSpanCount(ctx, opts, plainTrace)
	add("plain phoenix", "0", n, err)
	if !opts.SkipHyperDXVerify {
		n, err = hyperdxTraceCount(ctx, opts, genAITrace)
		add("gen_ai hyperdx", ">0", n, err)
		n, err = hyperdxTraceCount(ctx, opts, plainTrace)
		add("plain hyperdx", ">0", n, err)
	}
	attrs := make([]any, 0, 2*len(results))
	for _, r := range results {
		attrs = append(attrs, strings.ReplaceAll(r.name, " ", "_"), r.count)
	}
	opts.Logger.Info("collector smoke: probe counts", attrs...)
	err = joinProbeErrors(results)
	if err != nil && !opts.SkipHyperDXVerify {
		if schemaErr := hyperdxRequireSeededTracesTable(ctx, opts); schemaErr != nil {
			return errors.Join(err, schemaErr)
		}
	}
	return err
}

// joinProbeErrors describes every failed probe, or returns nil when all passed.
func joinProbeErrors(results []probeResult) error {
	var parts []string
	for _, r := range results {
		if !r.ok() {
			parts = append(parts, fmt.Sprintf("%s want %s got %d err=%v", r.name, r.want, r.count, r.err))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return errors.New(strings.Join(parts, "; "))
}

// withCollectorDefaults fills empty options from the environment. It fails when an
// endpoint the smoke needs is still unset, or when POLYPUS_HYPERDX_CLICKHOUSE_FALLBACK
// holds a word that is not on or off.
func (o CollectorOptions) withCollectorDefaults() (CollectorOptions, error) {
	out := o
	if strings.TrimSpace(out.OTLPEndpoint) == "" {
		out.OTLPEndpoint = config.EnvOr("POLYPUS_OTLP_ENDPOINT", strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")))
	}
	if strings.TrimSpace(out.PhoenixBaseURL) == "" {
		out.PhoenixBaseURL = strings.TrimSpace(os.Getenv("PHOENIX_BASE_URL"))
	}
	if strings.TrimSpace(out.PhoenixProject) == "" {
		out.PhoenixProject = config.EnvOr("PHOENIX_PROJECT", "default")
	}
	if strings.TrimSpace(out.PhoenixAPIKey) == "" {
		out.PhoenixAPIKey = strings.TrimSpace(os.Getenv("PHOENIX_API_KEY"))
	}
	if strings.TrimSpace(out.HyperDXBaseURL) == "" {
		out.HyperDXBaseURL = strings.TrimSpace(os.Getenv("HYPERDX_BASE_URL"))
	}
	if strings.TrimSpace(out.HyperDXAPIKey) == "" {
		out.HyperDXAPIKey = strings.TrimSpace(os.Getenv("HYPERDX_API_KEY"))
	}
	if strings.TrimSpace(out.HyperDXContainer) == "" {
		out.HyperDXContainer = config.EnvOr("POLYPUS_HYPERDX_CONTAINER", "polypus-hyperdx")
	}
	if out.PollInterval <= 0 {
		out.PollInterval = DefaultCollectorPollInterval
	}
	if out.Logger == nil {
		out.Logger = slog.New(slog.DiscardHandler)
	}
	// The environment can only turn the fallback off; a caller's DisableHyperDXCH stays.
	on, err := config.ParseEnvBool("POLYPUS_HYPERDX_CLICKHOUSE_FALLBACK", true)
	if err != nil {
		return out, derrors.Wrap(err, derrors.CodeInvalid, opRunCollector, "POLYPUS_HYPERDX_CLICKHOUSE_FALLBACK")
	}
	if !on {
		out.DisableHyperDXCH = true
	}
	var missing []string
	if out.OTLPEndpoint == "" {
		missing = append(missing, "POLYPUS_OTLP_ENDPOINT (or OTEL_EXPORTER_OTLP_ENDPOINT)")
	}
	if out.PhoenixBaseURL == "" {
		missing = append(missing, "PHOENIX_BASE_URL")
	}
	if out.HyperDXBaseURL == "" && !out.SkipHyperDXVerify {
		missing = append(missing, "HYPERDX_BASE_URL")
	}
	if len(missing) > 0 {
		return out, derrors.New(derrors.CodeInvalid, opRunCollector, "set "+strings.Join(missing, ", "))
	}
	return out, nil
}

func exportCollectorSpan(ctx context.Context, endpoint, spanName string, attrs ...attribute.KeyValue) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return "", fmt.Errorf("missing OTLP endpoint")
	}

	// Build the resource first, so no exporter (gRPC connection) exists on its error path.
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("polypus-local-collector-smoke"),
		),
	)
	if err != nil {
		return "", fmt.Errorf("collector smoke: otlp resource: %w", err)
	}

	var exp sdktrace.SpanExporter
	if useGRPCOTLPEndpoint(endpoint) {
		grpcEndpoint, insecure, err := normalizeGRPCEndpoint(endpoint)
		if err != nil {
			return "", fmt.Errorf("collector smoke: otlp grpc endpoint: %w", err)
		}
		opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(grpcEndpoint)}
		if insecure {
			opts = append(opts, otlptracegrpc.WithInsecure())
		}
		exp, err = otlptracegrpc.New(ctx, opts...)
		if err != nil {
			return "", fmt.Errorf("collector smoke: otlp grpc exporter: %w", err)
		}
	} else {
		httpURL, err := normalizeHTTPEndpoint(endpoint)
		if err != nil {
			return "", fmt.Errorf("collector smoke: otlp http endpoint: %w", err)
		}
		exp, err = otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(httpURL))
		if err != nil {
			return "", fmt.Errorf("collector smoke: otlp http exporter: %w", err)
		}
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithBatcher(exp),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	defer func() {
		_ = tp.Shutdown(ctx) // the caller's deadline bounds the final export.
	}()

	tracer := tp.Tracer("polypus-local-collector-smoke")
	ctx, span := tracer.Start(ctx, spanName, trace.WithNewRoot())
	span.SetAttributes(attrs...)
	traceID := span.SpanContext().TraceID().String()
	span.End()
	if err := tp.ForceFlush(ctx); err != nil {
		return "", fmt.Errorf("collector smoke: otlp flush: %w", err)
	}
	return traceID, nil
}

func useGRPCOTLPEndpoint(endpoint string) bool {
	lower := strings.ToLower(endpoint)
	if strings.HasPrefix(lower, "grpc://") {
		return true
	}
	if strings.Contains(lower, ":4317") && !strings.Contains(lower, ":4318") {
		return true
	}
	return false
}

func normalizeGRPCEndpoint(endpoint string) (host string, insecure bool, err error) {
	raw := strings.TrimSpace(endpoint)
	insecure = true
	endpoint = strings.TrimPrefix(raw, "grpc://")
	if strings.HasPrefix(endpoint, "https://") {
		endpoint = strings.TrimPrefix(endpoint, "https://")
		insecure = false
	} else if strings.HasPrefix(endpoint, "http://") {
		endpoint = strings.TrimPrefix(endpoint, "http://")
		insecure = true
	}
	if idx := strings.Index(endpoint, "/"); idx >= 0 {
		endpoint = endpoint[:idx]
	}
	if endpoint == "" {
		return "", false, fmt.Errorf("invalid gRPC OTLP endpoint")
	}
	return endpoint, insecure, nil
}

func normalizeHTTPEndpoint(endpoint string) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	if u.Scheme == "" {
		u.Scheme = "http"
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/traces"
	}
	return u.String(), nil
}

func phoenixSpanCount(ctx context.Context, opts CollectorOptions, traceID string) (int, error) {
	n, err := phoenixSpanCountREST(ctx, opts, traceID)
	if err == nil {
		return n, nil
	}
	if errors.Is(err, errPhoenixRESTUnavailable) {
		return phoenixSpanCountGraphQL(ctx, opts, traceID)
	}
	return 0, err
}

func phoenixSpanCountREST(ctx context.Context, opts CollectorOptions, traceID string) (int, error) {
	traceID, err := normalizeTraceIDHex(traceID)
	if err != nil {
		return 0, err
	}
	base := strings.TrimRight(opts.PhoenixBaseURL, "/")
	project := url.PathEscape(opts.PhoenixProject)
	u := fmt.Sprintf("%s/v1/projects/%s/spans?trace_id=%s&limit=5", base, project, url.QueryEscape(traceID))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, fmt.Errorf("collector smoke: phoenix request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if opts.PhoenixAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+opts.PhoenixAPIKey)
	}

	ans, err := opts.fetch(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("collector smoke: phoenix: %w", err)
	}
	if ans.status == http.StatusNotFound {
		return 0, errPhoenixRESTUnavailable
	}
	if !ans.ok() {
		return 0, fmt.Errorf("phoenix: %s: %s", ans.line, strings.TrimSpace(string(ans.body)))
	}
	body := ans.body
	trim := strings.TrimSpace(string(body))
	if strings.HasPrefix(trim, "<") || strings.HasPrefix(strings.ToLower(trim), "<!doctype") {
		return 0, errPhoenixRESTUnavailable
	}

	var parsed struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, errPhoenixRESTUnavailable
	}
	return len(parsed.Data), nil
}

type hyperdxSource struct {
	ID   string `json:"id"`
	HID  string `json:"_id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (s hyperdxSource) sourceID() string {
	if id := strings.TrimSpace(s.ID); id != "" {
		return id
	}
	return strings.TrimSpace(s.HID)
}

type hyperdxConnection struct {
	ID  string `json:"id"`
	HID string `json:"_id"`
}

func (c hyperdxConnection) connectionID() string {
	if id := strings.TrimSpace(c.ID); id != "" {
		return id
	}
	return strings.TrimSpace(c.HID)
}

func hyperdxTraceCount(ctx context.Context, opts CollectorOptions, traceID string) (int, error) {
	n, err := hyperdxSearchV2(ctx, opts, traceID)
	if err == nil {
		return n, nil
	}
	if !errors.Is(err, errHyperDXAPIUnavailable) {
		return 0, err
	}
	n, err = hyperdxClickhouseHTTP(ctx, opts, traceID)
	if err == nil {
		return n, nil
	}
	if !errors.Is(err, errHyperDXAPIUnavailable) || opts.DisableHyperDXCH {
		return 0, err
	}
	return hyperdxClickhouseDocker(ctx, opts.Policies, opts.HyperDXContainer, traceID)
}

type hyperdxSearchPayload struct {
	SourceID      string `json:"sourceId"`
	StartTime     string `json:"startTime"`
	EndTime       string `json:"endTime"`
	Where         string `json:"where"`
	WhereLanguage string `json:"whereLanguage"`
	Select        string `json:"select"`
	MaxResults    int    `json:"maxResults"`
}

func hyperdxSearchV2(ctx context.Context, opts CollectorOptions, traceID string) (int, error) {
	traceID, err := normalizeTraceIDHex(traceID)
	if err != nil {
		return 0, err
	}
	sourceID, err := hyperdxTraceSourceID(ctx, opts)
	if err != nil {
		return 0, err
	}
	return hyperdxSearchCount(ctx, opts, sourceID, traceID)
}

// hyperdxRequest builds a HyperDX v2 API request with the API key, when set.
func (o CollectorOptions) hyperdxRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(o.HyperDXBaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("collector smoke: hyperdx request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if o.HyperDXAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.HyperDXAPIKey)
	}
	return req, nil
}

// hyperdxTraceSourceID returns the id of HyperDX's trace source.
// ClickStack 2.47 serves GET /api/sources with `_id`; newer builds serve /api/v2/sources with `id`.
func hyperdxTraceSourceID(ctx context.Context, opts CollectorOptions) (string, error) {
	var last error
	for _, path := range []string{"/api/v2/sources", "/api/sources"} {
		req, err := opts.hyperdxRequest(ctx, http.MethodGet, path, nil)
		if err != nil {
			return "", err
		}
		ans, err := opts.fetch(ctx, req)
		if err != nil {
			return "", fmt.Errorf("collector smoke: hyperdx sources: %w", err)
		}
		if ans.status == http.StatusNotFound ||
			(ans.status == http.StatusUnauthorized && opts.HyperDXAPIKey == "") {
			last = errHyperDXAPIUnavailable
			continue
		}
		if !ans.ok() {
			return "", fmt.Errorf("hyperdx: sources: %s: %s", ans.line, strings.TrimSpace(string(ans.body)))
		}
		sources, err := decodeListOrData[hyperdxSource](ans.body)
		if err != nil {
			return "", fmt.Errorf("hyperdx: decode sources: %w", err)
		}
		sourceID := pickHyperDXTraceSource(sources)
		if sourceID == "" {
			return "", fmt.Errorf("hyperdx: no trace source in %s", path)
		}
		return sourceID, nil
	}
	if last != nil {
		return "", last
	}
	return "", errHyperDXAPIUnavailable
}

// hyperdxSearchCount counts the rows HyperDX holds for traceID in the last 15 minutes.
func hyperdxSearchCount(ctx context.Context, opts CollectorOptions, sourceID, traceID string) (int, error) {
	now := time.Now().UTC()
	buf, err := json.Marshal(hyperdxSearchPayload{
		SourceID:      sourceID,
		StartTime:     now.Add(-15 * time.Minute).Format(time.RFC3339),
		EndTime:       now.Add(2 * time.Minute).Format(time.RFC3339),
		Where:         fmt.Sprintf("TraceId = '%s'", traceID),
		WhereLanguage: "sql",
		Select:        "TraceId",
		MaxResults:    10,
	})
	if err != nil {
		return 0, fmt.Errorf("collector smoke: hyperdx search payload: %w", err)
	}
	req, err := opts.hyperdxRequest(ctx, http.MethodPost, "/api/v2/search", buf)
	if err != nil {
		return 0, err
	}
	ans, err := opts.fetch(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("collector smoke: hyperdx search: %w", err)
	}
	if ans.status == http.StatusNotFound {
		return 0, errHyperDXAPIUnavailable
	}
	if !ans.ok() {
		return 0, fmt.Errorf("hyperdx: search: %s: %s", ans.line, strings.TrimSpace(string(ans.body)))
	}
	rows, err := decodeListOrData[json.RawMessage](ans.body)
	if err != nil {
		return 0, fmt.Errorf("hyperdx: decode search: %w", err)
	}
	return len(rows), nil
}

func pickHyperDXTraceSource(sources []hyperdxSource) string {
	for _, s := range sources {
		k := strings.ToLower(s.Kind)
		n := strings.ToLower(s.Name)
		if strings.Contains(k, "trace") || strings.Contains(n, "trace") {
			if id := s.sourceID(); id != "" {
				return id
			}
		}
	}
	if len(sources) > 0 {
		return sources[0].sourceID()
	}
	return ""
}

func hyperdxConnectionID(ctx context.Context, opts CollectorOptions) (string, error) {
	req, err := opts.hyperdxRequest(ctx, http.MethodGet, "/api/connections", nil)
	if err != nil {
		return "", err
	}
	ans, err := opts.fetch(ctx, req)
	if err != nil {
		return "", fmt.Errorf("collector smoke: hyperdx connections: %w", err)
	}
	if ans.status == http.StatusNotFound ||
		(ans.status == http.StatusUnauthorized && opts.HyperDXAPIKey == "") {
		return "", errHyperDXAPIUnavailable
	}
	if !ans.ok() {
		return "", fmt.Errorf("hyperdx: connections: %s: %s", ans.line, strings.TrimSpace(string(ans.body)))
	}
	conns, err := decodeListOrData[hyperdxConnection](ans.body)
	if err != nil {
		return "", fmt.Errorf("hyperdx: decode connections: %w", err)
	}
	for _, c := range conns {
		if id := c.connectionID(); id != "" {
			return id, nil
		}
	}
	return "", fmt.Errorf("hyperdx: no clickhouse connection")
}

func hyperdxClickhouseHTTP(ctx context.Context, opts CollectorOptions, traceID string) (int, error) {
	traceID, err := normalizeTraceIDHex(traceID)
	if err != nil {
		return 0, err
	}
	sql := fmt.Sprintf("SELECT count() FROM default.otel_traces WHERE TraceId = '%s'", traceID)
	body, err := hyperdxClickhouseSQL(ctx, opts, sql)
	if err != nil {
		return 0, err
	}
	return parseCountOutput(body)
}

func hyperdxClickhouseSQL(ctx context.Context, opts CollectorOptions, sql string) ([]byte, error) {
	connID, err := hyperdxConnectionID(ctx, opts)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(opts.HyperDXBaseURL, "/")+"/api/clickhouse-proxy", strings.NewReader(sql))
	if err != nil {
		return nil, fmt.Errorf("collector smoke: hyperdx clickhouse-proxy request: %w", err)
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("x-hyperdx-connection-id", connID)
	if opts.HyperDXAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+opts.HyperDXAPIKey)
	}
	ans, err := opts.fetch(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("collector smoke: hyperdx clickhouse-proxy: %w", err)
	}
	if ans.status == http.StatusNotFound {
		return nil, errHyperDXAPIUnavailable
	}
	if !ans.ok() {
		return nil, fmt.Errorf("hyperdx: clickhouse-proxy: %s: %s", ans.line, strings.TrimSpace(string(ans.body)))
	}
	return ans.body, nil
}

const hyperdxMaterializedColumn = "__hdx_materialized"

func hyperdxRequireSeededTracesTable(ctx context.Context, opts CollectorOptions) error {
	body, err := hyperdxClickhouseSQL(ctx, opts, "SELECT name FROM system.columns WHERE database = 'default' AND table = 'otel_traces'")
	if err != nil {
		return err
	}
	if !strings.Contains(string(body), hyperdxMaterializedColumn) {
		return fmt.Errorf("hyperdx: default.otel_traces is missing %s_* columns; ClickStack schema seed failed and OTLP HTTP :4318 is likely unbound", hyperdxMaterializedColumn)
	}
	return nil
}

func hyperdxClickhouseDocker(ctx context.Context, policies *outbound.Policies, container, traceID string) (int, error) {
	traceID, err := normalizeTraceIDHex(traceID)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(container) == "" {
		return 0, fmt.Errorf("hyperdx: clickhouse fallback: missing container name")
	}
	query := fmt.Sprintf("SELECT count() FROM default.otel_traces WHERE TraceId = '%s'", traceID)
	var out []byte
	err = policies.Run(ctx, outbound.DepDockerDaemon, func() error {
		cmd := exec.CommandContext(ctx, "docker", "exec", container, //nolint:gosec // G204: traceID is normalised hex and container is the smoke's own name
			"clickhouse-client", "--query", query)
		b, err := cmd.CombinedOutput()
		if err != nil {
			if dockerExecRetryable(err) {
				return outbound.Retry(fmt.Errorf("clickhouse exec: %w: %s", err, strings.TrimSpace(string(b))))
			}
			return outbound.Abort(fmt.Errorf("clickhouse exec: %w: %s", err, strings.TrimSpace(string(b))))
		}
		out = b
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("hyperdx: clickhouse fallback via %s: %w", container, err)
	}
	n, err := parseCountOutput(out)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// dockerExitDaemon is the exit status docker gives when docker itself failed (daemon
// unreachable, container not running yet) rather than the command it ran.
const dockerExitDaemon = 125

// dockerExecRetryable reports a docker exec failure worth retrying: docker itself
// failed, which a starting stack outgrows. A failed query (any other exit status) or
// a missing docker binary is not retried.
func dockerExecRetryable(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr) && exitErr.ExitCode() == dockerExitDaemon
}

func parseCountOutput(out []byte) (int, error) {
	s := strings.TrimSpace(string(out))
	if s == "" {
		return 0, nil
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return 0, fmt.Errorf("hyperdx: parse clickhouse count %q: %w", s, err)
	}
	return n, nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
