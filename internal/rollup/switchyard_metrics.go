package rollup

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

// MetricsFetch GETs Switchyard Prometheus text. The gateway injects a client
// from internal/clients/switchyardmetrics.
type MetricsFetch func(ctx context.Context) ([]byte, error)

// FailOpenScraper parses Switchyard Prometheus text for classifier fail-open.
type FailOpenScraper struct {
	Fetch  MetricsFetch
	Store  *Store
	Logger *slog.Logger

	mu       sync.Mutex
	lastSeen float64
}

const failOpenMetric = "switchyard_classifier_fail_open_total"

// ScrapeOnce fetches /metrics and adds the counter delta since the last scrape.
func (f *FailOpenScraper) ScrapeOnce(ctx context.Context) error {
	if f == nil || f.Store == nil || f.Fetch == nil {
		return nil
	}
	body, err := f.Fetch(ctx)
	if err != nil {
		return err
	}
	v, err := readFailOpenCounter(bytes.NewReader(body))
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delta := int64(v - f.lastSeen)
	if f.lastSeen > 0 && delta > 0 {
		f.Store.AddFailOpenDelta(delta)
	}
	f.lastSeen = v
	return nil
}

func readFailOpenCounter(r io.Reader) (float64, error) {
	sc := bufio.NewScanner(r)
	var total float64
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, failOpenMetric) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err != nil {
			continue
		}
		total += v
	}
	if err := sc.Err(); err != nil {
		return 0, derrors.Wrap(err, derrors.CodeInternal, "rollup.readFailOpenCounter", "scan")
	}
	return total, nil
}

// RunLoop scrapes on interval until ctx is done.
func (f *FailOpenScraper) RunLoop(ctx context.Context, interval time.Duration) func() {
	if f == nil || interval <= 0 {
		return func() {}
	}
	tick := time.NewTicker(interval)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-tick.C:
				scrapeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
				if err := f.ScrapeOnce(scrapeCtx); err != nil && f.Logger != nil {
					f.Logger.Warn("rollup: switchyard metrics scrape failed", "err", err)
				}
				cancel()
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}
