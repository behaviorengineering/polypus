package rollup

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func fixedClock(day time.Time) func() time.Time {
	return func() time.Time { return day }
}

func TestStoreUTCDayRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "rollup.sqlite")
	day := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	s, err := Config{Path: path, Clock: fixedClock(day)}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	s.RecordMix(MixCheap)
	s.RecordMix(MixStrong)
	s.RecordMix(MixOther)
	s.RecordTokens(10, 5, 0)
	s.RecordFailureLayer("cloudflare")
	s.RecordFailureLayer("leaf")
	s.RecordHopLatency(120)
	s.Flush(context.Background())

	s2, err := Config{Path: path, Clock: fixedClock(day)}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })

	got, err := s2.ListDays(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rows %d want 1", len(got))
	}
	row := got[0]
	if row.Day != "2026-03-15" ||
		row.CheapCount != 1 || row.StrongCount != 1 || row.OtherCount != 1 ||
		row.TokenPrompt != 10 || row.TokenCompletion != 5 || row.TokenTotal != 15 ||
		row.FailCloudflare != 1 || row.FailLeaf != 1 ||
		row.HopCount != 1 || row.HopSumMs != 120 || row.HopMaxMs != 120 {
		t.Fatalf("row mismatch: %+v", row)
	}
}

func TestCreateStoreRequiresPath(t *testing.T) {
	t.Parallel()
	_, err := Config{Clock: time.Now}.CreateStore()
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestCreateStoreCreatesMissingParentDir(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nested", "rollup.sqlite")
	s, err := Config{Path: path, Clock: time.Now}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
}
