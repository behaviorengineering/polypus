package rollup

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/hyperdx"
	"github.com/behaviorengineering/polypus/internal/clients/phoenix"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
	"github.com/behaviorengineering/polypus/internal/outbound"
)

// PhoenixIngestClient loads project cost and Phoenix Metrics from GraphQL.
type PhoenixIngestClient interface {
	CostSummary(ctx context.Context, projectID string, tr phoenix.TimeRange) (float64, error)
	TopModelsByCost(ctx context.Context, projectID string, tr phoenix.TimeRange) ([]phoenix.TopModelCost, error)
	DayMetrics(ctx context.Context, projectID string, tr phoenix.TimeRange) (phoenix.DayMetrics, error)
}

// HyperDXCountClient counts spans in HyperDX search.
type HyperDXCountClient interface {
	Count(ctx context.Context, start, end time.Time, where string) (int, error)
}

// ObsIngest polls Phoenix and HyperDX into SQLite rollups.
type ObsIngest struct {
	Phoenix PhoenixIngestClient
	HyperDX HyperDXCountClient
	Store   *Store
	Logger  *slog.Logger
	Project string
}

// ObsIngestConfig wires ObsIngest from env and outbound clients.
type ObsIngestConfig struct {
	PhoenixURL    string
	HyperDXURL    string
	HyperDXAPIKey string
	PhoenixClient PhoenixIngestClient
	HyperDXClient HyperDXCountClient
	Store         *Store
	Logger        *slog.Logger
	ProjectID     string
}

// CreateIngest returns nil when both Phoenix and HyperDX URLs are empty.
func (cfg ObsIngestConfig) CreateIngest() (*ObsIngest, error) {
	phoenixURL := strings.TrimSpace(cfg.PhoenixURL)
	hyperdxURL := strings.TrimSpace(cfg.HyperDXURL)
	if phoenixURL == "" && hyperdxURL == "" && cfg.PhoenixClient == nil && cfg.HyperDXClient == nil {
		return nil, nil
	}
	ing := &ObsIngest{
		Store:   cfg.Store,
		Logger:  cfg.Logger,
		Project: strings.TrimSpace(cfg.ProjectID),
	}
	if ing.Project == "" {
		ing.Project = phoenix.DefaultProjectRelayID
	}
	ing.Phoenix = cfg.PhoenixClient
	ing.HyperDX = cfg.HyperDXClient
	if ing.Phoenix == nil && ing.HyperDX == nil {
		return nil, nil
	}
	return ing, nil
}

// NewObsIngest builds an ingest with ready clients.
func NewObsIngest(store *Store, phoenixC PhoenixIngestClient, hyperdxC HyperDXCountClient, logger *slog.Logger) *ObsIngest {
	if store == nil || (phoenixC == nil && hyperdxC == nil) {
		return nil
	}
	return &ObsIngest{
		Store:   store,
		Phoenix: phoenixC,
		HyperDX: hyperdxC,
		Logger:  logger,
		Project: phoenix.DefaultProjectRelayID,
	}
}

type hyperdxCountSpec struct {
	where string
	apply func(*IngestSpanCounts, int64)
}

var hyperdxSpecs = []hyperdxCountSpec{
	{where: `SpanName LIKE '%CLIENT GET%'`, apply: func(d *IngestSpanCounts, n int64) { d.Chain = n }},
	{where: `(SpanName LIKE '%polypus.chat%' OR SpanName LIKE '%polypus.router%')`, apply: func(d *IngestSpanCounts, n int64) { d.LLM = n }},
	{where: `SpanName LIKE 'polypus.batch%'`, apply: func(d *IngestSpanCounts, n int64) { d.Batch = n }},
	{where: `SpanName LIKE 'polypus.speech%'`, apply: func(d *IngestSpanCounts, n int64) { d.Speech = n }},
	{where: `SpanName LIKE 'polypus.transcription%'`, apply: func(d *IngestSpanCounts, n int64) { d.Transcription = n }},
	{where: `SpanName LIKE 'polypus.embeddings%'`, apply: func(d *IngestSpanCounts, n int64) { d.Embeddings = n }},
	{where: `SpanName LIKE 'polypus.systemone%'`, apply: func(d *IngestSpanCounts, n int64) { d.SystemOne = n }},
	{where: `openinference_span_kind = 'TOOL'`, apply: func(d *IngestSpanCounts, n int64) { d.Tool = n }},
	{where: `openinference_span_kind = 'TOOL' AND StatusCode = 'ERROR'`, apply: func(d *IngestSpanCounts, n int64) { d.ToolError = n }},
}

// ScrapeOnce pulls Phoenix day costs and HyperDX window deltas.
func (o *ObsIngest) ScrapeOnce(ctx context.Context) error {
	if o == nil || o.Store == nil {
		return nil
	}
	now := o.Store.NowUTC()
	if o.Phoenix != nil {
		if err := o.scrapePhoenix(ctx, now); err != nil && o.Logger != nil {
			o.Logger.Warn("rollup: phoenix ingest", "err", err)
		}
	}
	if o.HyperDX != nil && o.Phoenix == nil {
		if err := o.scrapeHyperDX(ctx, now); err != nil && o.Logger != nil {
			o.Logger.Warn("rollup: hyperdx ingest", "err", err)
		}
	}
	return nil
}

func (o *ObsIngest) scrapePhoenix(ctx context.Context, now time.Time) error {
	const op = "rollup.scrapePhoenix"
	for i := 0; i < 8; i++ {
		day := now.AddDate(0, 0, -i).Format("2006-01-02")
		tr, err := phoenix.UTCDayTimeRange(day)
		if err != nil {
			return err
		}
		cost, err := o.Phoenix.CostSummary(ctx, o.Project, tr)
		if err != nil {
			return derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), op, "costSummary")
		}
		if err := o.Store.SetCostUSD(ctx, day, cost); err != nil {
			return err
		}
		metrics, err := o.Phoenix.DayMetrics(ctx, o.Project, tr)
		if err != nil {
			return derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), op, "dayMetrics")
		}
		if err := o.Store.SetPhoenixDayRollup(ctx, day, phoenixMetricsToRollup(metrics)); err != nil {
			return err
		}
		models, err := o.Phoenix.TopModelsByCost(ctx, o.Project, tr)
		if err != nil {
			return derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), op, "topModels")
		}
		rows := make([]ModelCostRow, 0, len(models))
		for _, m := range models {
			rows = append(rows, ModelCostRow{Model: m.Name, Cost: m.Cost, Tokens: m.Tokens})
		}
		if err := o.Store.ReplaceModelCostsForDay(ctx, day, rows); err != nil {
			return err
		}
	}
	return o.Store.SetIngestCursor(ctx, IngestCursor{
		Source:  IngestSourcePhoenix,
		LastEnd: now.Format(time.RFC3339),
		LastOK:  now.Format(time.RFC3339),
	})
}

func phoenixMetricsToRollup(m phoenix.DayMetrics) PhoenixDayRollup {
	return PhoenixDayRollup{
		ChainInventory:      m.ChainInventory,
		LLMSpans:            m.LLMSpans,
		Batch:               m.Batch,
		Speech:              m.Speech,
		Transcription:       m.Transcription,
		Embeddings:          m.Embeddings,
		SystemOne:           m.SystemOne,
		Tool:                m.Tool,
		ToolError:           m.ToolError,
		LatencyP50Ms:        m.LatencyP50Ms,
		LatencyP90Ms:        m.LatencyP90Ms,
		LatencyP99Ms:        m.LatencyP99Ms,
		HTTP429:             m.HTTP429,
		HTTP503:             m.HTTP503,
		Intervention:        m.Intervention,
		StreamDrop:          m.StreamDrop,
		AnnotationScoreMean: m.AnnotationMean,
	}
}

func (o *ObsIngest) scrapeHyperDX(ctx context.Context, now time.Time) error {
	const op = "rollup.scrapeHyperDX"
	cur, err := o.Store.GetIngestCursor(ctx, IngestSourceHyperDX)
	if err != nil {
		return err
	}
	start := now.Add(-time.Hour)
	if cur.LastEnd != "" {
		if t, err := time.Parse(time.RFC3339, cur.LastEnd); err == nil && t.Before(now) {
			start = t
		}
	}
	if !start.Before(now) {
		return nil
	}
	var totals IngestSpanCounts
	for _, spec := range hyperdxSpecs {
		n, err := o.HyperDX.Count(ctx, start, now, spec.where)
		if err != nil {
			return derrors.Wrap(err, derrors.CodeOr(err, derrors.CodeUnavailable), op, "count")
		}
		spec.apply(&totals, int64(n))
	}
	day := now.Format("2006-01-02")
	if err := o.Store.AddIngestSpanCounts(ctx, day, totals); err != nil {
		return err
	}
	return o.Store.SetIngestCursor(ctx, IngestCursor{
		Source:  IngestSourceHyperDX,
		LastEnd: now.Format(time.RFC3339),
		LastOK:  now.Format(time.RFC3339),
	})
}

// RunLoop scrapes on interval until ctx is done.
func (o *ObsIngest) RunLoop(ctx context.Context, interval time.Duration) func() {
	if o == nil || interval <= 0 {
		return func() {}
	}
	tick := time.NewTicker(interval)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer tick.Stop()
		scrape := func() {
			scrapeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			_ = o.ScrapeOnce(scrapeCtx)
			cancel()
		}
		scrape()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-tick.C:
				scrape()
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

// BuildObsIngestFromEnv constructs ObsIngest from PHOENIX_BASE_URL and HYPERDX_BASE_URL.
func BuildObsIngestFromEnv(store *Store, policies *outbound.Policies, logger *slog.Logger) *ObsIngest {
	phoenixURL := strings.TrimSpace(os.Getenv("PHOENIX_BASE_URL"))
	hyperdxURL := strings.TrimSpace(os.Getenv("HYPERDX_BASE_URL"))
	if phoenixURL == "" && hyperdxURL == "" {
		return nil
	}
	cfg := ObsIngestConfig{Store: store, Logger: logger}
	if phoenixURL != "" {
		pc, err := phoenix.Config{BaseURL: phoenixURL, HTTP: http.DefaultClient, Policies: policies}.CreateClient()
		if err != nil {
			if logger != nil {
				logger.Warn("rollup: phoenix ingest client", "err", err)
			}
		} else {
			cfg.PhoenixClient = pc
		}
	}
	if hyperdxURL != "" {
		hc, err := hyperdx.Config{
			BaseURL:  hyperdxURL,
			APIKey:   strings.TrimSpace(os.Getenv("HYPERDX_API_KEY")),
			HTTP:     http.DefaultClient,
			Policies: policies,
		}.CreateClient()
		if err != nil {
			if logger != nil {
				logger.Warn("rollup: hyperdx ingest client", "err", err)
			}
		} else {
			cfg.HyperDXClient = hc
		}
	}
	ing, err := cfg.CreateIngest()
	if err != nil {
		if logger != nil {
			logger.Warn("rollup: obs ingest", "err", err)
		}
		return nil
	}
	return ing
}

// ParseObsIngestInterval reads POLYPUS_OBS_INGEST_INTERVAL or default 5m.
func ParseObsIngestInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("POLYPUS_OBS_INGEST_INTERVAL"))
	if raw == "" {
		return 5 * time.Minute
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 5 * time.Minute
	}
	return d
}
