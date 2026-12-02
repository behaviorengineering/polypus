package gateway

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/rollup"
)

func TestRecorderIncrementsMixSpendAndLayer(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	s, err := rollup.Config{Path: path, Clock: func() time.Time { return day }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	rec := func(prompt, completion, total int64) {
		s.RecordTokens(prompt, completion, total)
	}

	s.RecordMix(rollup.MixCheap)
	s.RecordMix(rollup.MixStrong)
	s.RecordMix(rollup.MixOther)
	rec(10, 5, 15)
	s.RecordFailureLayer("cloudflare")
	s.Flush(context.Background())

	got, err := s.ListDays(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rows %d", len(got))
	}
	row := got[0]
	if row.CheapCount != 1 || row.StrongCount != 1 || row.OtherCount != 1 ||
		row.TokenPrompt != 10 || row.FailCloudflare != 1 {
		t.Fatalf("row %+v", row)
	}
}
