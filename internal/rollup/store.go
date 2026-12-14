package rollup

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"

	_ "modernc.org/sqlite"
)

// MixTier classifies a routed downstream model for daily mix charts.
type MixTier int

const (
	MixCheap MixTier = iota
	MixStrong
	MixOther
)

const flushTimeout = 2 * time.Second

// Config opens a Store.
type Config struct {
	Path   string
	Clock  func() time.Time
	Logger *slog.Logger
}

// Store keeps in-memory counters for the current UTC day and UPSERTs to SQLite.
type Store struct {
	path  string
	clock func() time.Time
	log   *slog.Logger
	db    *sql.DB

	mu       sync.Mutex
	day      string
	dirty    bool
	pending  dayRow
	flushCh  chan struct{}
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

type dayRow struct {
	CheapCount      int64
	StrongCount     int64
	OtherCount      int64
	TokenPrompt     int64
	TokenCompletion int64
	TokenTotal      int64
	FailCloudflare  int64
	FailPolypusBrk  int64
	FailSwitchyard  int64
	FailLeaf        int64
	HopCount        int64
	HopSumMs        int64
	HopMaxMs        int64
	LLMErrorCount   int64
	TraceCount      int64
	FailOpenTotal   int64
}

// IngestSpanCounts are HyperDX window deltas for one UTC day.
type IngestSpanCounts struct {
	Chain         int64
	LLM           int64
	Batch         int64
	Speech        int64
	Transcription int64
	Embeddings    int64
	SystemOne     int64
	Tool          int64
	ToolError     int64
}

// DaySnapshot is one persisted UTC day for JSON export.
type DaySnapshot struct {
	Day                    string  `json:"day"`
	CheapCount             int64   `json:"cheap_count"`
	StrongCount            int64   `json:"strong_count"`
	OtherCount             int64   `json:"other_count"`
	TokenPrompt            int64   `json:"token_prompt"`
	TokenCompletion        int64   `json:"token_completion"`
	TokenTotal             int64   `json:"token_total"`
	FailCloudflare         int64   `json:"fail_cloudflare"`
	FailPolypusBrk         int64   `json:"fail_polypus_breaker"`
	FailSwitchyard         int64   `json:"fail_switchyard"`
	FailLeaf               int64   `json:"fail_leaf"`
	HopCount               int64   `json:"hop_count"`
	HopSumMs               int64   `json:"hop_sum_ms"`
	HopMaxMs               int64   `json:"hop_max_ms"`
	LLMErrorCount          int64   `json:"llm_error_count"`
	TraceCount             int64   `json:"trace_count"`
	FailOpenTotal          int64   `json:"fail_open_total"`
	CostUSDTotal           float64 `json:"cost_usd_total"`
	ChainSpanCount         int64   `json:"chain_span_count"`
	LLMSpanCount           int64   `json:"llm_span_count"`
	BatchSpanCount         int64   `json:"batch_span_count"`
	SpeechSpanCount        int64   `json:"speech_span_count"`
	TranscriptionSpanCount int64   `json:"transcription_span_count"`
	EmbeddingsSpanCount    int64   `json:"embeddings_span_count"`
	SystemOneSpanCount     int64   `json:"systemone_span_count"`
	ToolSpanCount          int64   `json:"tool_span_count"`
	ToolErrorCount         int64   `json:"tool_error_count"`
	LatencyP50Ms           float64 `json:"latency_p50_ms"`
	LatencyP90Ms           float64 `json:"latency_p90_ms"`
	LatencyP99Ms           float64 `json:"latency_p99_ms"`
	HTTP429Count           int64   `json:"http_429_count"`
	HTTP503Count           int64   `json:"http_503_count"`
	InterventionCount      int64   `json:"intervention_count"`
	StreamDropCount        int64   `json:"stream_drop_count"`
	AnnotationScoreMean    float64 `json:"annotation_score_mean"`
}

// CreateStore opens the rollup database at cfg.Path.
func (cfg Config) CreateStore() (*Store, error) {
	const op = "rollup.CreateStore"
	if strings.TrimSpace(cfg.Path) == "" {
		return nil, derrors.New(derrors.CodeInvalid, op, "path required")
	}
	if cfg.Clock == nil {
		return nil, derrors.New(derrors.CodeInvalid, op, "clock required")
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Path), 0o700); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, op, "mkdir")
	}
	db, err := sql.Open("sqlite", cfg.Path)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, op, "open")
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := applyMigrations(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{
		path:    cfg.Path,
		clock:   cfg.Clock,
		log:     cfg.Logger,
		db:      db,
		flushCh: make(chan struct{}, 1),
		stopCh:  make(chan struct{}),
	}
	s.resetDayLocked(s.utcDay())
	return s, nil
}

// StartFlushLoop debounces UPSERT to SQLite every second until ctx ends.
func (s *Store) StartFlushLoop(ctx context.Context) func() {
	if s == nil {
		return func() {}
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				s.flushBounded(ctx)
				return
			case <-s.stopCh:
				s.flushBounded(ctx)
				return
			case <-tick.C:
				s.flushBounded(ctx)
			case <-s.flushCh:
				s.flushBounded(ctx)
			}
		}
	}()
	return func() {
		s.stopOnce.Do(func() { close(s.stopCh) })
		s.wg.Wait()
	}
}

// Close flushes and closes the database.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
	s.flushBounded(context.Background())
	return s.db.Close()
}

func (s *Store) flushBounded(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), flushTimeout)
	defer cancel()
	s.Flush(ctx)
}

func (s *Store) utcDay() string {
	return s.clock().UTC().Format("2006-01-02")
}

// NowUTC is the store clock in UTC (used by obs ingest).
func (s *Store) NowUTC() time.Time {
	if s == nil {
		return time.Now().UTC()
	}
	return s.clock().UTC()
}

func (s *Store) resetDayLocked(day string) {
	s.day = day
	s.pending = dayRow{}
	s.dirty = false
}

func (s *Store) ensureDay() {
	day := s.utcDay()
	if day != s.day {
		s.resetDayLocked(day)
	}
}

func (s *Store) markDirty() {
	s.dirty = true
	select {
	case s.flushCh <- struct{}{}:
	default:
	}
}

// RecordMix increments cheap, strong, or other mix counters.
func (s *Store) RecordMix(tier MixTier) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDay()
	switch tier {
	case MixCheap:
		s.pending.CheapCount++
	case MixStrong:
		s.pending.StrongCount++
	case MixOther:
		s.pending.OtherCount++
	}
	s.markDirty()
}

// RecordTokens adds token counts from one LLM hop.
func (s *Store) RecordTokens(prompt, completion, total int64) {
	if s == nil || (prompt == 0 && completion == 0 && total == 0) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDay()
	s.pending.TokenPrompt += prompt
	s.pending.TokenCompletion += completion
	if total > 0 {
		s.pending.TokenTotal += total
	} else {
		s.pending.TokenTotal += prompt + completion
	}
	s.pending.TraceCount++
	s.markDirty()
}

// RecordFailureLayer increments errors for polypus.failure.layer values.
func (s *Store) RecordFailureLayer(layer string) {
	if s == nil {
		return
	}
	layer = strings.TrimSpace(layer)
	if layer == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDay()
	switch layer {
	case "cloudflare":
		s.pending.FailCloudflare++
	case "polypus_breaker":
		s.pending.FailPolypusBrk++
	case "switchyard":
		s.pending.FailSwitchyard++
	case "leaf":
		s.pending.FailLeaf++
	default:
		return
	}
	s.pending.LLMErrorCount++
	s.markDirty()
}

// RecordHopLatency records one leaf hop duration in milliseconds.
func (s *Store) RecordHopLatency(ms int64) {
	if s == nil || ms < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDay()
	s.pending.HopCount++
	s.pending.HopSumMs += ms
	if ms > s.pending.HopMaxMs {
		s.pending.HopMaxMs = ms
	}
	s.markDirty()
}

// AddFailOpenDelta adds classifier fail-open events for today.
func (s *Store) AddFailOpenDelta(delta int64) {
	if s == nil || delta <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDay()
	s.pending.FailOpenTotal += delta
	s.markDirty()
}

// Flush writes the pending row when dirty.
func (s *Store) Flush(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return
	}
	day := s.day
	row := s.pending
	s.dirty = false
	s.mu.Unlock()

	const q = `
INSERT INTO daily_rollup (
	day, cheap_count, strong_count, other_count,
	token_prompt, token_completion, token_total,
	fail_cloudflare, fail_polypus_breaker, fail_switchyard, fail_leaf,
	hop_count, hop_sum_ms, hop_max_ms,
	llm_error_count, trace_count, fail_open_total
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(day) DO UPDATE SET
	cheap_count = cheap_count + excluded.cheap_count,
	strong_count = strong_count + excluded.strong_count,
	other_count = other_count + excluded.other_count,
	token_prompt = token_prompt + excluded.token_prompt,
	token_completion = token_completion + excluded.token_completion,
	token_total = token_total + excluded.token_total,
	fail_cloudflare = fail_cloudflare + excluded.fail_cloudflare,
	fail_polypus_breaker = fail_polypus_breaker + excluded.fail_polypus_breaker,
	fail_switchyard = fail_switchyard + excluded.fail_switchyard,
	fail_leaf = fail_leaf + excluded.fail_leaf,
	hop_count = hop_count + excluded.hop_count,
	hop_sum_ms = hop_sum_ms + excluded.hop_sum_ms,
	hop_max_ms = MAX(hop_max_ms, excluded.hop_max_ms),
	llm_error_count = llm_error_count + excluded.llm_error_count,
	trace_count = trace_count + excluded.trace_count,
	fail_open_total = fail_open_total + excluded.fail_open_total
`
	_, err := s.db.ExecContext(ctx, q,
		day, row.CheapCount, row.StrongCount, row.OtherCount,
		row.TokenPrompt, row.TokenCompletion, row.TokenTotal,
		row.FailCloudflare, row.FailPolypusBrk, row.FailSwitchyard, row.FailLeaf,
		row.HopCount, row.HopSumMs, row.HopMaxMs,
		row.LLMErrorCount, row.TraceCount, row.FailOpenTotal,
	)
	if err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		if s.log != nil {
			s.log.Warn("rollup: flush failed", "day", day, "err", err)
		}
		return
	}
	s.mu.Lock()
	s.pending = dayRow{}
	s.mu.Unlock()
}

// ListDays returns up to limit most recent UTC days from SQLite (newest first).
func (s *Store) ListDays(ctx context.Context, limit int) ([]DaySnapshot, error) {
	if s == nil {
		return nil, derrors.New(derrors.CodeInvalid, "rollup.ListDays", "store nil")
	}
	if limit <= 0 {
		limit = 30
	}
	const q = `
SELECT day, cheap_count, strong_count, other_count,
	token_prompt, token_completion, token_total,
	fail_cloudflare, fail_polypus_breaker, fail_switchyard, fail_leaf,
	hop_count, hop_sum_ms, hop_max_ms,
	llm_error_count, trace_count, fail_open_total,
	cost_usd_total, chain_span_count, llm_span_count, batch_span_count,
	speech_span_count, transcription_span_count, embeddings_span_count,
	systemone_span_count, tool_span_count, tool_error_count,
	latency_p50_ms, latency_p90_ms, latency_p99_ms,
	http_429_count, http_503_count, intervention_count, stream_drop_count,
	annotation_score_mean
FROM daily_rollup
ORDER BY day DESC
LIMIT ?
`
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, "rollup.ListDays", "query")
	}
	defer func() { _ = rows.Close() }()
	var out []DaySnapshot
	for rows.Next() {
		var d DaySnapshot
		if err := rows.Scan(
			&d.Day, &d.CheapCount, &d.StrongCount, &d.OtherCount,
			&d.TokenPrompt, &d.TokenCompletion, &d.TokenTotal,
			&d.FailCloudflare, &d.FailPolypusBrk, &d.FailSwitchyard, &d.FailLeaf,
			&d.HopCount, &d.HopSumMs, &d.HopMaxMs,
			&d.LLMErrorCount, &d.TraceCount, &d.FailOpenTotal,
			&d.CostUSDTotal, &d.ChainSpanCount, &d.LLMSpanCount, &d.BatchSpanCount,
			&d.SpeechSpanCount, &d.TranscriptionSpanCount, &d.EmbeddingsSpanCount,
			&d.SystemOneSpanCount, &d.ToolSpanCount, &d.ToolErrorCount,
			&d.LatencyP50Ms, &d.LatencyP90Ms, &d.LatencyP99Ms,
			&d.HTTP429Count, &d.HTTP503Count, &d.InterventionCount, &d.StreamDropCount,
			&d.AnnotationScoreMean,
		); err != nil {
			return nil, derrors.Wrap(err, derrors.CodeInternal, "rollup.ListDays", "scan")
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, "rollup.ListDays", "rows")
	}
	return out, nil
}

// PendingForTests returns the in-memory pending row for the current day.
func (s *Store) PendingForTests() (string, dayRow) {
	if s == nil {
		return "", dayRow{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.day, s.pending
}

func (s *Store) String() string {
	if s == nil {
		return "rollup.Store(nil)"
	}
	return fmt.Sprintf("rollup.Store{%s}", s.path)
}
