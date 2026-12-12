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
