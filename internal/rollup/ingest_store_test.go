package rollup

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestIngestStoreV2RoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	day := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	store, err := Config{Path: path, Clock: func() time.Time { return day }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := store.SetCostUSD(ctx, "2026-03-10", 9.5); err != nil {
		t.Fatal(err)
	}
	if err := store.AddIngestSpanCounts(ctx, "2026-03-10", IngestSpanCounts{Chain: 3, LLM: 2}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceModelCostsForDay(ctx, "2026-03-10", []ModelCostRow{{Model: "m1", Cost: 1, Tokens: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetIngestCursor(ctx, IngestCursor{Source: IngestSourcePhoenix, LastEnd: "t1", LastOK: "t1"}); err != nil {
		t.Fatal(err)
	}
	ok, err := store.HasIngestCursor(ctx)
	if err != nil || !ok {
		t.Fatalf("cursor ok=%v err=%v", ok, err)
	}
	days, err := store.ListDays(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 1 || days[0].CostUSDTotal != 9.5 || days[0].ChainSpanCount != 3 {
		t.Fatalf("%+v", days[0])
	}
}

func TestSetPhoenixDayRollupAbsolute(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	day := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	store, err := Config{Path: path, Clock: func() time.Time { return day }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	r1 := PhoenixDayRollup{ChainInventory: 5, LLMSpans: 2, LatencyP50Ms: 18, HTTP429: 1}
	r2 := PhoenixDayRollup{ChainInventory: 9, LLMSpans: 2, LatencyP50Ms: 20, HTTP429: 1}
	if err := store.SetPhoenixDayRollup(ctx, "2026-03-10", r1); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPhoenixDayRollup(ctx, "2026-03-10", r2); err != nil {
		t.Fatal(err)
	}
	days, err := store.ListDays(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if days[0].ChainSpanCount != 9 || days[0].LatencyP50Ms != 20 {
		t.Fatalf("%+v", days[0])
	}
}

func TestListModelCosts(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	day := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	store, err := Config{Path: path, Clock: func() time.Time { return day }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := store.ReplaceModelCostsForDay(ctx, "2026-03-10", []ModelCostRow{{Model: "m1", Cost: 2, Tokens: 1}}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListModelCosts(ctx, 7)
	if err != nil || len(rows) != 1 || rows[0].Day != "2026-03-10" || rows[0].Cost != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}
