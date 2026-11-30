package tsserve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func decode(t *testing.T, observability bool) serveConfig {
	t.Helper()
	data, err := render(observability)
	if err != nil {
		t.Fatal(err)
	}
	var cfg serveConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("serve.json does not parse: %v\n%s", err, data)
	}
	return cfg
}

func TestRenderWithoutObservability(t *testing.T) {
	cfg := decode(t, false)
	if len(cfg.TCP) != 1 || !cfg.TCP["443"].HTTPS {
		t.Fatalf("TCP should hold only HTTPS 443: %+v", cfg.TCP)
	}
	if got := cfg.Web[certDomain].Handlers["/"].Proxy; got != "http://gateway:1320" {
		t.Fatalf("proxy %q", got)
	}
	if funnel, ok := cfg.AllowFunnel[certDomain]; !ok || funnel {
		t.Fatalf("funnel must be present and off: %+v", cfg.AllowFunnel)
	}
}

func TestRenderWithObservability(t *testing.T) {
	cfg := decode(t, true)
	otlp := map[string]string{"4317": "otelcol:4317", "4318": "otelcol:4318"}
	for port, target := range otlp {
		if got := cfg.TCP[port].TCPForward; got != target {
			t.Fatalf("port %s forwards to %q want %q", port, got, target)
		}
		if cfg.TCP[port].HTTPS {
			t.Fatalf("OTLP port %s must not terminate HTTPS", port)
		}
	}
	ui := map[string]string{"6006": "http://phoenix:6006", "8080": "http://hyperdx:8080"}
	for port, proxy := range ui {
		if !cfg.TCP[port].HTTPS {
			t.Fatalf("UI port %s must terminate HTTPS", port)
		}
		if cfg.TCP[port].TCPForward != "" {
			t.Fatalf("UI port %s must not TCP-forward, got %q", port, cfg.TCP[port].TCPForward)
		}
		host := webHost(port)
		if got := cfg.Web[host].Handlers["/"].Proxy; got != proxy {
			t.Fatalf("web %s proxy %q want %q", host, got, proxy)
		}
		if funnel, ok := cfg.AllowFunnel[host]; !ok || funnel {
			t.Fatalf("funnel must be present and off for %s: %+v", host, cfg.AllowFunnel)
		}
	}
	if !cfg.TCP["443"].HTTPS {
		t.Fatal("443 must stay HTTPS")
	}
}

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tailscale")
	path, err := Write(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "serve.json") {
		t.Fatalf("path %q", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
