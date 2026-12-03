package rollup

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestFailOpenScrapesStoreDelta(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "rollup.sqlite")
	day := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	s, err := Config{Path: path, Clock: fixedClock(day)}.CreateStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	var n int
	fetch := func(context.Context) ([]byte, error) {
		n++
		if n == 1 {
			return []byte("switchyard_classifier_fail_open_total{judge_model=\"j\"} 3\n"), nil
		}
		return []byte("switchyard_classifier_fail_open_total{judge_model=\"j\"} 5\n"), nil
	}
	scraper := &FailOpenScraper{Fetch: fetch, Store: s}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	if err := scraper.ScrapeOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := scraper.ScrapeOnce(ctx); err != nil {
		t.Fatal(err)
	}
	s.Flush(context.Background())

	got, err := s.ListDays(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].FailOpenTotal != 2 {
		t.Fatalf("fail_open %+v", got)
	}
}
