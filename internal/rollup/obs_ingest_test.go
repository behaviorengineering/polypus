package rollup

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/clients/phoenix"
)

type fakePhoenix struct {
	costByDay    map[string]float64
	metricsByDay map[string]phoenix.DayMetrics
	calls        int
}

func (f *fakePhoenix) CostSummary(ctx context.Context, _ string, tr phoenix.TimeRange) (float64, error) {
	f.calls++
	day := tr.Start[:10]
	if v, ok := f.costByDay[day]; ok {
		return v, nil
	}
	return 0, nil
}

func (f *fakePhoenix) TopModelsByCost(context.Context, string, phoenix.TimeRange) ([]phoenix.TopModelCost, error) {
	return nil, nil
}

func (f *fakePhoenix) DayMetrics(_ context.Context, _ string, tr phoenix.TimeRange) (phoenix.DayMetrics, error) {
	day := tr.Start[:10]
	if v, ok := f.metricsByDay[day]; ok {
		return v, nil
	}
	return phoenix.DayMetrics{ChainInventory: 7, LLMSpans: 3}, nil
}

type fakeHyperDX struct {
	count int
	calls int
}

func (f *fakeHyperDX) Count(ctx context.Context, start, end time.Time, where string) (int, error) {
	f.calls++
	return f.count, nil
}

func TestObsIngestPhoenixSpanCountsAbsolute(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	store, err := Config{Path: path, Clock: func() time.Time { return base }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fp := &fakePhoenix{costByDay: map[string]float64{"2026-03-10": 1}, metricsByDay: map[string]phoenix.DayMetrics{
		"2026-03-10": {ChainInventory: 100, LLMSpans: 40},
	}}
	ing := NewObsIngest(store, fp, &fakeHyperDX{count: 99}, nil)
	ctx := context.Background()
	if err := ing.ScrapeOnce(ctx); err != nil {
		t.Fatal(err)
	}
	fp.metricsByDay["2026-03-10"] = phoenix.DayMetrics{ChainInventory: 100, LLMSpans: 40}
	if err := ing.ScrapeOnce(ctx); err != nil {
		t.Fatal(err)
	}
	days, err := store.ListDays(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if days[0].ChainSpanCount != 100 || days[0].LLMSpanCount != 40 {
		t.Fatalf("SET absolute got %+v", days[0])
	}
}

func TestObsIngestHyperDXWatermark(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	cur := base
	store, err := Config{Path: path, Clock: func() time.Time { return cur }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	hdx := &fakeHyperDX{count: 5}
	ing := NewObsIngest(store, nil, hdx, nil)
	ctx := context.Background()
	if err := ing.scrapeHyperDX(ctx, base); err != nil {
		t.Fatal(err)
	}
	cur = base.Add(time.Minute)
	if err := ing.scrapeHyperDX(ctx, cur); err != nil {
		t.Fatal(err)
	}
	days, err := store.ListDays(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if days[0].ChainSpanCount != 10 {
		t.Fatalf("chain %d want 10 (two windows)", days[0].ChainSpanCount)
	}
}

func TestObsIngestPhoenixSetsCost(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	day := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	store, err := Config{Path: path, Clock: func() time.Time { return day }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fp := &fakePhoenix{costByDay: map[string]float64{"2026-03-10": 4.2}}
	ing := NewObsIngest(store, fp, nil, nil)
	if err := ing.ScrapeOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	days, err := store.ListDays(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) == 0 || days[0].CostUSDTotal != 4.2 {
		t.Fatalf("got %+v", days)
	}
}
