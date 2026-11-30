//go:build integration

package integration

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/smoke/otelcol"
)

func TestSmokeOtelFanout(t *testing.T) {
	if os.Getenv("POLYPUS_SMOKE_OTEL") != "1" {
		t.Skip("opt-in: POLYPUS_SMOKE_OTEL=1 with Docker for phoenix, hyperdx, otelcol")
	}
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	if err := dockerComposeUp(ctx, root); err != nil {
		t.Fatalf("obs stack: %v", err)
	}
	if err := waitHyperDXOTLP(ctx); err != nil {
		t.Fatalf("hyperdx otlp: %v", err)
	}
	if err := waitOtelcolReady(ctx); err != nil {
		t.Fatalf("otelcol: %v", err)
	}

	smokeCtx, smokeCancel := context.WithTimeout(ctx, otelcol.DefaultCollectorSmokeTimeout)
	defer smokeCancel()
	if err := otelcol.RunCollector(smokeCtx, otelcol.CollectorOptions{
		OTLPEndpoint:   "http://127.0.0.1:4317",
		PhoenixBaseURL: "http://127.0.0.1:6006",
		HyperDXBaseURL: "http://127.0.0.1:8080",
		Logger:         slog.New(slog.NewTextHandler(t.Output(), nil)),
	}); err != nil {
		t.Fatal(err)
	}
}

func dockerComposeUp(ctx context.Context, root string) error {
	//nolint:gosec // G204: the compose file is this repository's own, found from the module root.
	cmd := exec.CommandContext(ctx, "docker", "compose", "-f", filepath.Join(root, "docker-compose.yml"),
		"up", "-d", "phoenix", "hyperdx", "otelcol")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, string(out))
	}
	return nil
}

func waitOtelcolReady(ctx context.Context) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(60 * time.Second)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://127.0.0.1:13133/")
		if err == nil {
			_ = resp.Body.Close() // a readiness probe reads only the status.
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if err := sleepContext(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return context.DeadlineExceeded
}

const hyperdxContainer = "polypus-hyperdx"

// waitHyperDXOTLP fails closed when ClickStack's bundled collector is not
// listening on 4318 (schema seed failure leaves OpAMP on 4320 only).
func waitHyperDXOTLP(ctx context.Context) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(60 * time.Second)
	}
	var last string
	for time.Now().Before(deadline) {
		//nolint:gosec // G204: container name is this stack's compose name.
		cmd := exec.CommandContext(ctx, "docker", "exec", hyperdxContainer,
			"bash", "-c", "echo >/dev/tcp/127.0.0.1/4318")
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		last = strings.TrimSpace(string(out))
		if last == "" {
			last = err.Error()
		}
		if err := sleepContext(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf(
		"ClickStack OTLP HTTP :4318 is not listening on %s (%s); 4320 is OpAMP, not traces; check docker exec %s cat /var/log/otel-collector.log",
		hyperdxContainer, last, hyperdxContainer)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
