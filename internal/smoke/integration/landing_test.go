//go:build integration

package integration

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/behaviorengineering/polypus/internal/gateway/assets"
)

func TestGatewayLanding(t *testing.T) {
	h, err := Shared()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.BaseURL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type: %q", ct)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	html := string(body)
	if !strings.Contains(html, "/health") || !strings.Contains(html, "/media/banner.webp") {
		t.Fatalf("body missing links:\n%s", html)
	}

	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, h.BaseURL+"/media/banner.webp", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("banner status: %d", resp2.StatusCode)
	}
	if resp2.Header.Get("Content-Type") != "image/webp" {
		t.Fatalf("banner content-type: %q", resp2.Header.Get("Content-Type"))
	}
	banner, err := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	if len(banner) != len(assets.BannerWebP()) {
		t.Fatalf("banner len: got %d want %d", len(banner), len(assets.BannerWebP()))
	}
}

const mixCardSel = `article.graph-card[data-id="cheap-vs-strong-mix-over-time"]`

func TestGatewayLandingCharts(t *testing.T) {
	ctx, cancel := startGraphsChrome(t)
	defer cancel()
	dims, err := chromedp.Run(ctx, chromedp.Evaluate[chartDims](`(function () {
		var el = document.querySelector(".graph-chart");
		if (!el || typeof echarts === "undefined") return { w: 0, h: 0 };
		var inst = echarts.getInstanceByDom(el);
		if (!inst) return { w: 0, h: 0 };
		return { w: inst.getWidth(), h: inst.getHeight() };
	})()`))
	if err != nil {
		t.Fatal(err)
	}
	if dims.W <= 0 || dims.H <= 0 {
		t.Fatalf("chart size: w=%v h=%v", dims.W, dims.H)
	}
}

func TestGatewayLandingChartsCapture(t *testing.T) {
	path := strings.TrimSpace(os.Getenv("POLYPUS_CAPTURE_GRAPHS"))
	if path == "" {
		t.Skip("set POLYPUS_CAPTURE_GRAPHS to a PNG path")
	}
	ctx, cancel := startGraphsChrome(t)
	defer cancel()
	if err := chromedp.Do(ctx, chromedp.WaitVisible(mixCardSel)); err != nil {
		t.Fatal(err)
	}
	png, err := chromedp.Run(ctx, chromedp.ScreenshotScale(mixCardSel, 2))
	if err != nil {
		t.Fatal(err)
	}
	if len(png) == 0 {
		t.Fatal("empty screenshot")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
}

type chartDims struct {
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func startGraphsChrome(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	if err := requireChromeForCharts(t); err != nil {
		t.Skip(err.Error())
	}
	h := Start(t, Options{Mode: ModeCloudflare, SeedRollup: true})
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.WindowSize(1280, 900),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	ctx, cancelTimeout := context.WithTimeout(browserCtx, 45*time.Second)
	cancel := func() {
		cancelTimeout()
		cancelBrowser()
		cancelAlloc()
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(h.BaseURL+"/#graphs")); err != nil {
		cancel()
		t.Fatal(err)
	}
	ok, err := chromedp.Run(ctx, chromedp.Poll[bool](
		`document.getElementById("graph-grid")?.dataset?.loaded === "1"`,
		chromedp.WithPollingInterval(200*time.Millisecond),
		chromedp.WithPollingTimeout(20*time.Second),
	))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if !ok {
		cancel()
		t.Fatal("graph-grid not loaded")
	}
	return ctx, cancel
}

func requireChromeForCharts(t *testing.T) error {
	t.Helper()
	if p := strings.TrimSpace(os.Getenv("CHROME_PATH")); p != "" {
		if _, err := os.Stat(p); err == nil {
			return nil
		}
		return fmt.Errorf("CHROME_PATH not executable: %s", p)
	}
	candidates := []string{
		"google-chrome",
		"google-chrome-stable",
		"chromium",
		"chromium-browser",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	}
	for _, name := range candidates {
		if _, err := exec.LookPath(name); err == nil {
			return nil
		}
		if _, err := os.Stat(name); err == nil {
			return nil
		}
	}
	ci := strings.TrimSpace(os.Getenv("CI"))
	if ci == "true" || ci == "1" {
		t.Fatal("chrome not found for CI landing charts test")
	}
	return fmt.Errorf("chrome not found; install Chrome or set CHROME_PATH")
}
