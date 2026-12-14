package rollup

import (
	"context"
	"database/sql"
	"errors"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

const (
	IngestSourcePhoenix = "phoenix"
	IngestSourceHyperDX = "hyperdx"
)

// ModelCostRow is one model's cost for a UTC day.
type ModelCostRow struct {
	Day    string
	Model  string
	Cost   float64
	Tokens int64
}

// PhoenixDayRollup is absolute Phoenix Metrics for one UTC day (SET, not ADD).
type PhoenixDayRollup struct {
	ChainInventory      int64
	LLMSpans            int64
	Batch               int64
	Speech              int64
	Transcription       int64
	Embeddings          int64
	SystemOne           int64
	Tool                int64
	ToolError           int64
	LatencyP50Ms        float64
	LatencyP90Ms        float64
	LatencyP99Ms        float64
	HTTP429             int64
	HTTP503             int64
	Intervention        int64
	StreamDrop          int64
	AnnotationScoreMean float64
}

// IngestCursor is the watermark for one ingest source.
type IngestCursor struct {
	Source  string
	LastEnd string
	LastOK  string
}

// SetCostUSD sets Phoenix cost for a UTC day (absolute total, not additive).
func (s *Store) SetCostUSD(ctx context.Context, day string, usd float64) error {
	if s == nil {
		return derrors.New(derrors.CodeInvalid, "rollup.SetCostUSD", "store nil")
	}
	const q = `
INSERT INTO daily_rollup (day, cost_usd_total) VALUES (?, ?)
ON CONFLICT(day) DO UPDATE SET cost_usd_total = excluded.cost_usd_total
`
	_, err := s.db.ExecContext(ctx, q, day, usd)
	if err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, "rollup.SetCostUSD", "exec")
	}
	return nil
}

// SetPhoenixDayRollup sets Phoenix-derived daily columns for a UTC day.
func (s *Store) SetPhoenixDayRollup(ctx context.Context, day string, d PhoenixDayRollup) error {
	if s == nil {
		return derrors.New(derrors.CodeInvalid, "rollup.SetPhoenixDayRollup", "store nil")
	}
	const q = `
INSERT INTO daily_rollup (
	day, chain_span_count, llm_span_count, batch_span_count,
	speech_span_count, transcription_span_count, embeddings_span_count,
	systemone_span_count, tool_span_count, tool_error_count,
	latency_p50_ms, latency_p90_ms, latency_p99_ms,
	http_429_count, http_503_count, intervention_count, stream_drop_count,
	annotation_score_mean
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(day) DO UPDATE SET
	chain_span_count = excluded.chain_span_count,
	llm_span_count = excluded.llm_span_count,
	batch_span_count = excluded.batch_span_count,
	speech_span_count = excluded.speech_span_count,
	transcription_span_count = excluded.transcription_span_count,
	embeddings_span_count = excluded.embeddings_span_count,
	systemone_span_count = excluded.systemone_span_count,
	tool_span_count = excluded.tool_span_count,
	tool_error_count = excluded.tool_error_count,
	latency_p50_ms = excluded.latency_p50_ms,
	latency_p90_ms = excluded.latency_p90_ms,
	latency_p99_ms = excluded.latency_p99_ms,
	http_429_count = excluded.http_429_count,
	http_503_count = excluded.http_503_count,
	intervention_count = excluded.intervention_count,
	stream_drop_count = excluded.stream_drop_count,
	annotation_score_mean = excluded.annotation_score_mean
`
	_, err := s.db.ExecContext(ctx, q,
		day, d.ChainInventory, d.LLMSpans, d.Batch, d.Speech, d.Transcription, d.Embeddings,
		d.SystemOne, d.Tool, d.ToolError,
		d.LatencyP50Ms, d.LatencyP90Ms, d.LatencyP99Ms,
		d.HTTP429, d.HTTP503, d.Intervention, d.StreamDrop, d.AnnotationScoreMean,
	)
	if err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, "rollup.SetPhoenixDayRollup", "exec")
	}
	return nil
}

// ListModelCosts returns model cost rows for recent UTC days (newest days first).
func (s *Store) ListModelCosts(ctx context.Context, limitDays int) ([]ModelCostRow, error) {
	if s == nil {
		return nil, derrors.New(derrors.CodeInvalid, "rollup.ListModelCosts", "store nil")
	}
	if limitDays <= 0 {
		limitDays = 30
	}
	const q = `
SELECT day, model, cost, tokens
FROM daily_model_cost
WHERE day IN (
	SELECT DISTINCT day FROM daily_model_cost ORDER BY day DESC LIMIT ?
)
ORDER BY day ASC, cost DESC
`
	rows, err := s.db.QueryContext(ctx, q, limitDays)
	if err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, "rollup.ListModelCosts", "query")
	}
	defer func() { _ = rows.Close() }()
	var out []ModelCostRow
	for rows.Next() {
		var row ModelCostRow
		if err := rows.Scan(&row.Day, &row.Model, &row.Cost, &row.Tokens); err != nil {
			return nil, derrors.Wrap(err, derrors.CodeInternal, "rollup.ListModelCosts", "scan")
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, derrors.Wrap(err, derrors.CodeInternal, "rollup.ListModelCosts", "rows")
	}
	return out, nil
}

// AddIngestSpanCounts adds HyperDX span-count deltas for a UTC day.
func (s *Store) AddIngestSpanCounts(ctx context.Context, day string, d IngestSpanCounts) error {
	if s == nil {
		return derrors.New(derrors.CodeInvalid, "rollup.AddIngestSpanCounts", "store nil")
	}
	const q = `
INSERT INTO daily_rollup (
	day, chain_span_count, llm_span_count, batch_span_count,
	speech_span_count, transcription_span_count, embeddings_span_count,
	systemone_span_count, tool_span_count, tool_error_count
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(day) DO UPDATE SET
	chain_span_count = chain_span_count + excluded.chain_span_count,
	llm_span_count = llm_span_count + excluded.llm_span_count,
	batch_span_count = batch_span_count + excluded.batch_span_count,
	speech_span_count = speech_span_count + excluded.speech_span_count,
	transcription_span_count = transcription_span_count + excluded.transcription_span_count,
	embeddings_span_count = embeddings_span_count + excluded.embeddings_span_count,
	systemone_span_count = systemone_span_count + excluded.systemone_span_count,
	tool_span_count = tool_span_count + excluded.tool_span_count,
	tool_error_count = tool_error_count + excluded.tool_error_count
`
	_, err := s.db.ExecContext(ctx, q, day, d.Chain, d.LLM, d.Batch, d.Speech, d.Transcription, d.Embeddings, d.SystemOne, d.Tool, d.ToolError)
	if err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, "rollup.AddIngestSpanCounts", "exec")
	}
	return nil
}

// ReplaceModelCostsForDay replaces daily_model_cost rows for one UTC day.
func (s *Store) ReplaceModelCostsForDay(ctx context.Context, day string, rows []ModelCostRow) error {
	if s == nil {
		return derrors.New(derrors.CodeInvalid, "rollup.ReplaceModelCostsForDay", "store nil")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, "rollup.ReplaceModelCostsForDay", "begin")
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM daily_model_cost WHERE day = ?`, day); err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, "rollup.ReplaceModelCostsForDay", "delete")
	}
	const ins = `INSERT INTO daily_model_cost (day, model, cost, tokens) VALUES (?, ?, ?, ?)`
	for _, row := range rows {
		if _, err := tx.ExecContext(ctx, ins, day, row.Model, row.Cost, row.Tokens); err != nil {
			return derrors.Wrap(err, derrors.CodeInternal, "rollup.ReplaceModelCostsForDay", "insert")
		}
	}
	if err := tx.Commit(); err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, "rollup.ReplaceModelCostsForDay", "commit")
	}
	return nil
}

// GetIngestCursor returns the watermark for source, or empty LastEnd when missing.
func (s *Store) GetIngestCursor(ctx context.Context, source string) (IngestCursor, error) {
	if s == nil {
		return IngestCursor{}, derrors.New(derrors.CodeInvalid, "rollup.GetIngestCursor", "store nil")
	}
	var c IngestCursor
	c.Source = source
	err := s.db.QueryRowContext(ctx, `SELECT last_end, last_ok FROM ingest_cursor WHERE source = ?`, source).
		Scan(&c.LastEnd, &c.LastOK)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return IngestCursor{}, derrors.Wrap(err, derrors.CodeInternal, "rollup.GetIngestCursor", "query")
	}
	return c, nil
}

// SetIngestCursor records a successful scrape watermark.
func (s *Store) SetIngestCursor(ctx context.Context, c IngestCursor) error {
	if s == nil {
		return derrors.New(derrors.CodeInvalid, "rollup.SetIngestCursor", "store nil")
	}
	const q = `
INSERT INTO ingest_cursor (source, last_end, last_ok) VALUES (?, ?, ?)
ON CONFLICT(source) DO UPDATE SET last_end = excluded.last_end, last_ok = excluded.last_ok
`
	_, err := s.db.ExecContext(ctx, q, c.Source, c.LastEnd, c.LastOK)
	if err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, "rollup.SetIngestCursor", "exec")
	}
	return nil
}

// HasIngestCursor is true when any ingest source has been recorded.
func (s *Store) HasIngestCursor(ctx context.Context) (bool, error) {
	if s == nil {
		return false, derrors.New(derrors.CodeInvalid, "rollup.HasIngestCursor", "store nil")
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ingest_cursor`).Scan(&n)
	if err != nil {
		return false, derrors.Wrap(err, derrors.CodeInternal, "rollup.HasIngestCursor", "query")
	}
	return n > 0, nil
}
