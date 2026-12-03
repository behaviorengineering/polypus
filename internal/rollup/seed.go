package rollup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

// SeedConfig writes illustrative multi-day rollup rows for tests and local dev.
type SeedConfig struct {
	Path string
	Days int
	// Start is the first UTC calendar day; when zero, 2026-03-01 is used.
	Start time.Time
}

// Seed upserts one UTC day per iteration with mix, tokens, failures, hop latency, and fail-open.
func (cfg SeedConfig) Seed(ctx context.Context) error {
	const op = "rollup.Seed"
	path := filepath.Clean(strings.TrimSpace(cfg.Path))
	if path == "" {
		return derrors.New(derrors.CodeInvalid, op, "path required")
	}
	days := cfg.Days
	if days <= 0 {
		days = 7
	}
	start := cfg.Start
	if start.IsZero() {
		start = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return derrors.Wrap(err, derrors.CodeInternal, op, "mkdir")
	}

	var now time.Time
	store, err := Config{
		Path: path,
		Clock: func() time.Time {
			return now
		},
	}.CreateStore()
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	for i := range days {
		now = start.AddDate(0, 0, i)
		cheap := int64(90 - i*8)
		strong := int64(10 + i*8)
		tokens := int64(100_000 + i*25_000)
		prompt := tokens * 3 / 5
		completion := tokens - prompt

		for range cheap {
			store.RecordMix(MixCheap)
		}
		for range strong {
			store.RecordMix(MixStrong)
		}
		store.RecordTokens(prompt, completion, tokens)
		store.RecordHopLatency(400 + int64(i)*120)
		if i%3 == 1 {
			store.RecordFailureLayer("cloudflare")
		}
		if i%4 == 2 {
			store.RecordFailureLayer("leaf")
		}
		store.AddFailOpenDelta(int64(i % 2))
		store.Flush(ctx)
	}
	return nil
}
