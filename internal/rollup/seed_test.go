package rollup

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestSeedDemoDays(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollup.sqlite")
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if err := (SeedConfig{Path: path, Days: 7, Start: start}).Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	store, err := Config{Path: path, Clock: func() time.Time { return start }}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rows, err := store.ListDays(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 7 {
		t.Fatalf("rows %d want 7", len(rows))
	}
	for i := 0; i < len(rows)-1; i++ {
		if rows[i].Day <= rows[i+1].Day {
			t.Fatalf("order: %s before %s", rows[i].Day, rows[i+1].Day)
		}
	}
	for _, row := range rows {
		if row.CheapCount == 0 || row.StrongCount == 0 || row.TokenTotal == 0 {
			t.Fatalf("empty column on %s: %+v", row.Day, row)
		}
	}
}
