//go:build integration

package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/config"
	"github.com/behaviorengineering/polypus/internal/rollup"

	"github.com/behaviorengineering/polypus/internal/smoke"
)

const modulePath = "github.com/behaviorengineering/polypus"

// Options configures harness startup.
type Options struct {
	Live       bool
	Mode       Mode
	SeedRollup bool
}

type childEnvConfig struct {
	disableSwitchyard bool
	switchyardBaseURL string
	polypusBackendURL string // POLYPUS_BACKEND_URL (overrides mlx_local when CLI env is set).
}

// Harness is a running polypus gateway for integration smoke.
type Harness struct {
	BaseURL string
	Opts    Options

	binPath  string
	cmd      *exec.Cmd
	mockCF   *httptest.Server
	mockMLX  *httptest.Server
	mockSY   *httptest.Server
	childEnv []string
	envCfg   childEnvConfig

	tmpRoot string
	logBuf  bytes.Buffer
	logMu   sync.Mutex
	// exited closes when the gateway process ends; one goroutine owns Wait.
	exited chan struct{}
}

var (
	sharedHarness *Harness
	sharedOnce    sync.Once
	sharedErr     error
)

// LiveFromEnv reports whether POLYPUS_SMOKE_LIVE=1.
func LiveFromEnv() bool {
	return strings.TrimSpace(os.Getenv("POLYPUS_SMOKE_LIVE")) == "1"
}

// BatchLiveFromEnv reports whether live integration should run the batch channel
// (POLYPUS_SMOKE_BATCH=1). Default live CI and smoke-all omit batch (slow Workers AI).
func BatchLiveFromEnv() bool {
	return strings.TrimSpace(os.Getenv("POLYPUS_SMOKE_BATCH")) == "1"
}

// Shared returns the package-level harness started from TestMain.
func Shared() (*Harness, error) {
	return sharedHarness, sharedErr
}

// StartShared boots the gateway once for the integration package.
func StartShared(opts Options) error {
	sharedOnce.Do(func() {
		sharedHarness, sharedErr = startHarness(opts)
	})
	return sharedErr
}

// Start boots a dedicated gateway (for tests that need isolation).
func Start(tb testing.TB, opts Options) *Harness {
	h, err := startHarness(opts)
	if err != nil {
		tb.Fatalf("integration harness: %v", err)
	}
	tb.Cleanup(h.Stop)
	return h
}

func startHarness(opts Options) (*Harness, error) {
	root, err := moduleRoot()
	if err != nil {
		return nil, err
	}
	tmpRoot, err := os.MkdirTemp("", "polypus-integration-")
	if err != nil {
		return nil, fmt.Errorf("temp dir: %w", err)
	}

	h := &Harness{Opts: opts, tmpRoot: tmpRoot}
	switch opts.Mode {
	case ModeMLX:
		if err := h.setupMLX(); err != nil {
			h.Stop()
			return nil, err
		}
	case ModeRouter:
		if err := h.setupRouter(); err != nil {
			h.Stop()
			return nil, err
		}
	case ModeCloudflare:
		if err := h.setupCloudflare(opts.Live); err != nil {
			h.Stop()
			return nil, err
		}
	default:
		h.Stop()
		return nil, fmt.Errorf("integration: unknown mode %d", opts.Mode)
	}
	if opts.SeedRollup {
		if err := h.seedRollupDemo(); err != nil {
			h.Stop()
			return nil, err
		}
	}

	bin := filepath.Join(tmpRoot, "polypus")
	if err := buildGateway(root, bin); err != nil {
		h.Stop()
		return nil, err
	}
	h.binPath = bin

	deadline := 30 * time.Second
	if opts.Live {
		deadline = 120 * time.Second
	}
	if err := h.startHealthy(deadline); err != nil {
		h.Stop()
		return nil, fmt.Errorf("%w\n--- gateway log ---\n%s", err, h.gatewayLog())
	}
	return h, nil
}

// startHealthy starts the gateway on a free port and waits for /health. The port
// probe can race another process for the port, so a gateway that exits during
// start is retried on a fresh port.
func (h *Harness) startHealthy(timeout time.Duration) error {
	const attempts = 3
	var err error
	for range attempts {
		port, perr := freePort()
		if perr != nil {
			return perr
		}
		h.BaseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
		if err = h.startServe(port); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err = waitHealth(ctx, h.BaseURL, h.exited)
		cancel()
		if !errors.Is(err, errGatewayExited) {
			return err
		}
	}
	return err
}

// setupCloudflare prepares the shared Cloudflare harness: live Workers AI, or the mock.
func (h *Harness) setupCloudflare(live bool) error {
	if live {
		return h.setupLive()
	}
	return h.setupHermetic()
}

func (h *Harness) setupHermetic() error {
	h.mockCF = startMockCloudflare()
	cfV1 := strings.TrimRight(h.mockCF.URL, "/") + "/client/v4/accounts/test/ai/v1"
	configPath := filepath.Join(h.tmpRoot, "config.yaml")
	if err := writeHermeticConfig(configPath, cfV1); err != nil {
		return err
	}
	h.envCfg.disableSwitchyard = true
	return h.prepareChildEnv(configPath)
}

func (h *Harness) setupMLX() error {
	h.mockMLX = startMockMLX()
	configPath := filepath.Join(h.tmpRoot, "config.yaml")
	if err := writeMlxConfig(configPath, h.mockMLX.URL); err != nil {
		return fmt.Errorf("write mlx config: %w", err)
	}
	h.envCfg.disableSwitchyard = true
	h.envCfg.polypusBackendURL = h.mockMLX.URL
	return h.prepareChildEnv(configPath)
}

func (h *Harness) setupRouter() error {
	h.mockSY = startMockSwitchyard()
	h.mockCF = startMockCloudflare()
	h.mockMLX = startMockMLX()
	cfV1 := strings.TrimRight(h.mockCF.URL, "/") + "/client/v4/accounts/test/ai/v1"
	syDir := filepath.Join(h.tmpRoot, "switchyard")
	if err := os.MkdirAll(syDir, 0o750); err != nil {
		return fmt.Errorf("switchyard dir: %w", err)
	}
	configPath := filepath.Join(h.tmpRoot, "config.yaml")
	routesPath := filepath.Join(syDir, "routes.toml")
	if err := writeRouterConfig(configPath, cfV1, h.mockSY.URL, h.mockMLX.URL, routesPath); err != nil {
		return fmt.Errorf("write router config: %w", err)
	}
	h.envCfg.switchyardBaseURL = h.mockSY.URL
	h.envCfg.polypusBackendURL = h.mockMLX.URL
	return h.prepareChildEnv(configPath)
}

func (h *Harness) setupLive() error {
	key := strings.TrimSpace(os.Getenv("CF_AI_API_KEY"))
	acct := strings.TrimSpace(os.Getenv("CF_ACCOUNT_ID"))
	if key == "" || acct == "" {
		return fmt.Errorf("live smoke requires CF_AI_API_KEY and CF_ACCOUNT_ID")
	}
	configPath := filepath.Join(h.tmpRoot, "config.yaml")
	if err := writeLiveConfig(configPath, acct); err != nil {
		return err
	}
	h.envCfg.disableSwitchyard = true
	return h.prepareChildEnv(configPath)
}

func (h *Harness) seedRollupDemo() error {
	home := filepath.Join(h.tmpRoot, "home")
	stateDir := filepath.Join(home, ".local", "state", "polypus")
	path := filepath.Join(stateDir, config.RollupDBFile)
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return fmt.Errorf("rollup state dir: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := (rollup.SeedConfig{Path: path, Days: 7}).Seed(ctx); err != nil {
		return fmt.Errorf("rollup seed: %w", err)
	}
	return nil
}

func (h *Harness) prepareChildEnv(configPath string) error {
	home := filepath.Join(h.tmpRoot, "home")
	for _, sub := range []string{"batch"} {
		if err := os.MkdirAll(filepath.Join(h.tmpRoot, sub), 0o750); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(home, 0o750); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(home, ".local", "state", "polypus"), 0o750); err != nil {
		return fmt.Errorf("state dir: %w", err)
	}
	h.childEnv = childEnv(configPath, h.tmpRoot, home, h.envCfg)
	return nil
}

func childEnv(configPath, tmpRoot, home string, cfg childEnvConfig) []string {
	overrides := map[string]string{
		"POLYPUS_CONFIG":    configPath,
		"POLYPUS_BATCH_DIR": filepath.Join(tmpRoot, "batch"),
		"HOME":              home,
		"XDG_CONFIG_HOME":   filepath.Join(home, ".config"),
		"XDG_STATE_HOME":    filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME":    filepath.Join(home, ".cache"),
		"POLYPUS_OTEL":      "0",
		"POLYPUS_PHOENIX":   "0",
		"POLYPUS_HYPERDX":   "0",
		"CF_AI_API_KEY":     config.EnvOr("CF_AI_API_KEY", "test-token"),
		"CF_ACCOUNT_ID":     config.EnvOr("CF_ACCOUNT_ID", "test"),
	}
	if cfg.disableSwitchyard {
		overrides["POLYPUS_SWITCHYARD"] = "0"
	} else if strings.TrimSpace(cfg.switchyardBaseURL) != "" {
		overrides["POLYPUS_SWITCHYARD"] = "1"
		overrides["POLYPUS_SWITCHYARD_BASE_URL"] = strings.TrimRight(cfg.switchyardBaseURL, "/")
	}
	if u := strings.TrimSpace(cfg.polypusBackendURL); u != "" {
		overrides["POLYPUS_BACKEND_URL"] = strings.TrimRight(u, "/")
		overrides["POLYPUS_MLX_URL"] = ""
		overrides["POLYPUS_MLX_HOST"] = ""
		overrides["POLYPUS_MLX_PORT"] = ""
	}
	out := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if _, ok := overrides[key]; ok {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func (h *Harness) startServe(port int) error {
	h.cmd = exec.Command(h.binPath, "serve", "--host", "127.0.0.1", "--port", fmt.Sprintf("%d", port)) //nolint:gosec // G204: the binary this harness just built.
	h.cmd.Env = h.childEnv
	// A writer rather than pipes: Wait closes pipes before readers finish, which
	// would lose the last log lines, the ones a failed start prints.
	h.cmd.Stdout = logWriter{h}
	h.cmd.Stderr = logWriter{h}
	if runtime.GOOS != "windows" {
		h.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := h.cmd.Start(); err != nil {
		return fmt.Errorf("start serve: %w", err)
	}
	exited := make(chan struct{})
	h.exited = exited
	cmd := h.cmd
	go func() {
		_ = cmd.Wait() // the exit is what matters; the log says why.
		close(exited)
	}()
	return nil
}

// logWriter appends the gateway's output to the harness log.
type logWriter struct{ h *Harness }

func (w logWriter) Write(p []byte) (int, error) {
	w.h.logMu.Lock()
	defer w.h.logMu.Unlock()
	return w.h.logBuf.Write(p)
}

func (h *Harness) gatewayLog() string {
	h.logMu.Lock()
	defer h.logMu.Unlock()
	const logTailMax = 64 << 10
	data := h.logBuf.Bytes()
	if len(data) > logTailMax {
		data = data[len(data)-logTailMax:]
	}
	return string(data)
}

// Stop tears down the gateway and temp resources.
func (h *Harness) Stop() {
	if h == nil {
		return
	}
	if h.cmd != nil && h.cmd.Process != nil {
		if runtime.GOOS != "windows" {
			_ = syscall.Kill(-h.cmd.Process.Pid, syscall.SIGTERM)
		} else {
			_ = h.cmd.Process.Signal(os.Interrupt)
		}
		select {
		case <-h.exited:
		case <-time.After(10 * time.Second):
			_ = h.cmd.Process.Kill()
			<-h.exited
		}
	}
	if h.mockCF != nil {
		h.mockCF.Close()
		h.mockCF = nil
	}
	if h.mockMLX != nil {
		h.mockMLX.Close()
		h.mockMLX = nil
	}
	if h.mockSY != nil {
		h.mockSY.Close()
		h.mockSY = nil
	}
	h.cleanupDirs()
}

func (h *Harness) cleanupDirs() {
	if h == nil || h.tmpRoot == "" {
		return
	}
	if os.Getenv("POLYPUS_SMOKE_KEEP") == "1" {
		return
	}
	_ = os.RemoveAll(h.tmpRoot)
	h.tmpRoot = ""
}

// SmokeOpts builds smoke.Options for the running gateway.
func (h *Harness) SmokeOpts(channels []string) smoke.Options {
	opts := smoke.Options{
		BaseURL:   h.BaseURL,
		Channels:  channels,
		RequireCF: h.Opts.Live,
	}
	opts.Normalize()
	return opts
}

// RunSmoke executes smoke.Run with an appropriate timeout.
func (h *Harness) RunSmoke(ctx context.Context, channels []string) ([]smoke.Result, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, fmt.Errorf("integration: context deadline required")
	}
	return smoke.Run(ctx, h.SmokeOpts(channels))
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			data, err := os.ReadFile(filepath.Join(dir, "go.mod")) //nolint:gosec // G304: go.mod found walking up from the working directory.
			if err != nil {
				return "", err
			}
			if strings.Contains(string(data), modulePath) {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("integration: module root not found for %s", modulePath)
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = ln.Close() }()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("integration: unexpected listen addr")
	}
	return addr.Port, nil
}

func buildGateway(moduleRoot, outPath string) error {
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", outPath, "./cmd/polypus") //nolint:gosec // G204: outPath is the harness temp dir.
	cmd.Dir = moduleRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go build: %w: %s", err, string(out))
	}
	return nil
}

// errGatewayExited is a gateway that stopped before it was healthy.
var errGatewayExited = errors.New("integration: gateway exited before it was healthy")

// waitHealth polls /health until it answers 2xx, ctx ends, or the gateway exits.
func waitHealth(ctx context.Context, baseURL string, exited <-chan struct{}) error {
	client := &http.Client{Timeout: 2 * time.Second}
	healthURL := strings.TrimRight(baseURL, "/") + "/health"
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			code := resp.StatusCode
			_ = resp.Body.Close() // only the status matters.
			if code >= 200 && code < 300 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("integration: gateway not healthy: %w", ctx.Err())
		case <-exited:
			return errGatewayExited
		case <-tick.C:
		}
	}
}
