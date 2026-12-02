package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/deploy"
	"github.com/behaviorengineering/polypus/internal/deploy/envconfig"
	"github.com/behaviorengineering/polypus/internal/deploy/secrets"
)

// deployFixture lays out an isolated deploy state folder and an environment: the
// files a deploy plan reads, with no keyring or Docker involved. The user config dir is
// isolated so no test reads the developer's own environment.
func deployFixture(t *testing.T) (root, config, pins string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(envconfig.ConfigEnv, "")
	root = t.TempDir()
	t.Setenv(deploy.StateDirEnv, root)
	env := t.TempDir()
	pins = filepath.Join(env, "images.env")
	writeFiles(t, env, map[string]string{
		"config.yaml":  "identifier: work\ntailnet: corp.ts.net\ngateway: gateway.yaml\n",
		"gateway.yaml": "backends:\n  openrouter:\n    base_url: https://openrouter.ai/api/v1\n    auth:\n      bearer_env: OPENROUTER_API_KEY\n",
		"images.env": strings.Join([]string{
			"POLYPUS_IMAGE=ghcr.io/behaviorengineering/polypus:0.3.0",
			"SWITCHYARD_IMAGE=ghcr.io/behaviorengineering/polypus-switchyard:0.3.0",
			"PHOENIX_IMAGE=arizephoenix/phoenix:version-5.8.0",
			"HYPERDX_IMAGE=clickhouse/clickstack-local:2.10.0",
			"TAILSCALE_IMAGE=tailscale/tailscale:v1.102.4",
			"OTELCOL_IMAGE=otel/opentelemetry-collector-contrib:0.120.0",
		}, "\n") + "\n",
	})
	return root, filepath.Join(env, "config.yaml"), pins
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeployBareShowsHelpExit2(t *testing.T) {
	code, out, _ := captureRun([]string{"deploy"})
	if code != 2 {
		t.Fatalf("exit %d want 2", code)
	}
	if !strings.Contains(out, "run") || !strings.Contains(out, "init") {
		t.Fatalf("deploy help missing subcommands: %q", out)
	}
}

func TestDeployRunDryRunWritesNothing(t *testing.T) {
	root, config, pins := deployFixture(t)
	code, out, errOut := captureRun([]string{"deploy", "run", "--dry-run", "--config", config, "--images", pins})
	if code != 0 {
		t.Fatalf("exit %d want 0\nstdout=%s\nstderr=%s", code, out, errOut)
	}
	gateway := filepath.Join(filepath.Dir(config), "gateway.yaml")
	for _, want := range []string{"deploy: environment work (" + config + ")", "keyring service polypus-work", "health and smoke at https://polypus-work.corp.ts.net", "on tailnet corp.ts.net first", "deploy: gateway config " + gateway, "deploy: images " + pins, "OPENROUTER_API_KEY", "dry run"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout missing %q:\n%s", want, out)
		}
	}
	for _, name := range []string{".env.deploy", ".env.images"} {
		if _, err := os.Stat(filepath.Join(root, "polypus-work", name)); !os.IsNotExist(err) {
			t.Fatalf("dry run wrote %s (stat err %v)", name, err)
		}
	}
}

func TestDeployRunFindsEnvironmentFromEnv(t *testing.T) {
	_, config, pins := deployFixture(t)
	t.Setenv(envconfig.ConfigEnv, config)
	code, out, errOut := captureRun([]string{"deploy", "run", "--dry-run", "--images", pins})
	if code != 0 {
		t.Fatalf("exit %d want 0\nstderr=%s", code, errOut)
	}
	if !strings.Contains(out, "deploy: environment work") {
		t.Fatalf("stdout missing environment: %s", out)
	}
}

func TestDeployRunDevBuildNeedsImages(t *testing.T) {
	_, config, _ := deployFixture(t)
	code, _, errOut := captureRun([]string{"deploy", "run", "--dry-run", "--config", config})
	if code != 1 {
		t.Fatalf("exit %d want 1", code)
	}
	if !strings.Contains(errOut, "--images") {
		t.Fatalf("stderr should name --images: %q", errOut)
	}
}

func TestDeployRunNeedsEnvironment(t *testing.T) {
	_, _, pins := deployFixture(t)
	code, _, errOut := captureRun([]string{"deploy", "run", "--dry-run", "--images", pins})
	if code != 1 {
		t.Fatalf("exit %d want 1", code)
	}
	if !strings.Contains(errOut, "polypus deploy init") {
		t.Fatalf("stderr should point at init: %q", errOut)
	}
}

func TestDeployExportEnvDryRun(t *testing.T) {
	root, config, _ := deployFixture(t)
	code, out, errOut := captureRun([]string{"deploy", "export-env", "--dry-run", "--config", config})
	if code != 0 {
		t.Fatalf("exit %d want 0\nstderr=%s", code, errOut)
	}
	if !strings.Contains(out, "OPENROUTER_API_KEY") {
		t.Fatalf("stdout missing secret name: %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, "polypus-work", ".env.deploy")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote .env.deploy (stat err %v)", err)
	}
}

func TestDeployInit(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	dir := filepath.Join(xdg, "polypus", "deploy")

	code, out, errOut := captureRun([]string{"deploy", "init", "--dry-run"})
	if code != 0 || !strings.Contains(out, "would write") {
		t.Fatalf("dry run: exit %d stdout=%s stderr=%s", code, out, errOut)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("dry run created %s", dir)
	}

	if code, out, _ = captureRun([]string{"deploy", "init"}); code != 0 || !strings.Contains(out, "wrote") {
		t.Fatalf("first init: exit %d stdout=%s", code, out)
	}
	for _, name := range []string{"config.yaml", "gateway.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("init did not write %s: %v", name, err)
		}
	}
	if code, out, _ = captureRun([]string{"deploy", "init"}); code != 0 || strings.Contains(out, "wrote") {
		t.Fatalf("second init should keep both files: exit %d stdout=%s", code, out)
	}
}

func TestDeployRunPinsFollowObservability(t *testing.T) {
	_, config, _ := deployFixture(t)
	minimal := filepath.Join(filepath.Dir(config), "minimal.env")
	writeFiles(t, filepath.Dir(config), map[string]string{
		"minimal.env": "POLYPUS_IMAGE=ghcr.io/behaviorengineering/polypus:0.3.0\nTAILSCALE_IMAGE=tailscale/tailscale:v1.102.4\n",
		"config.yaml": "identifier: work\ntailnet: corp.ts.net\nobservability: false\n",
	})
	code, out, errOut := captureRun([]string{"deploy", "run", "--dry-run", "--config", config, "--images", minimal})
	if code != 0 {
		t.Fatalf("observability off with minimal pins: exit %d\nstderr=%s", code, errOut)
	}
	if !strings.Contains(out, "observability off") {
		t.Fatalf("stdout missing observability off:\n%s", out)
	}

	writeFiles(t, filepath.Dir(config), map[string]string{
		"config.yaml": "identifier: work\ntailnet: corp.ts.net\nobservability: true\n",
	})
	code, _, errOut = captureRun([]string{"deploy", "run", "--dry-run", "--config", config, "--images", minimal})
	if code != 1 || !strings.Contains(errOut, "PHOENIX_IMAGE") {
		t.Fatalf("observability on needs the Phoenix pin: exit %d stderr=%s", code, errOut)
	}
}

func TestDeployRunDryRunRecreateHyperDXClickHouse(t *testing.T) {
	_, config, pins := deployFixture(t)
	code, out, errOut := captureRun([]string{"deploy", "run", "--dry-run", "--recreate-hyperdx-clickhouse", "--config", config, "--images", pins})
	if code != 0 {
		t.Fatalf("exit %d want 0\nstdout=%s\nstderr=%s", code, out, errOut)
	}
	if !strings.Contains(out, "will recreate HyperDX ClickHouse volume") {
		t.Fatalf("stdout missing recreate plan:\n%s", out)
	}
	writeFiles(t, filepath.Dir(config), map[string]string{
		"config.yaml": "identifier: work\ntailnet: corp.ts.net\nobservability: false\n",
	})
	minimal := filepath.Join(filepath.Dir(config), "minimal.env")
	writeFiles(t, filepath.Dir(config), map[string]string{
		"minimal.env": "POLYPUS_IMAGE=ghcr.io/behaviorengineering/polypus:0.3.0\nTAILSCALE_IMAGE=tailscale/tailscale:v1.102.4\n",
	})
	code, out, errOut = captureRun([]string{"deploy", "run", "--dry-run", "--recreate-hyperdx-clickhouse", "--config", config, "--images", minimal})
	if code == 0 || !strings.Contains(errOut, "observability on") {
		t.Fatalf("observability off must refuse the flag: exit %d\nstdout=%s\nstderr=%s", code, out, errOut)
	}
}

func TestDeployRunHealthURLOverrideSkipsTailnet(t *testing.T) {
	_, config, pins := deployFixture(t)
	code, out, errOut := captureRun([]string{"deploy", "run", "--dry-run", "--config", config, "--images", pins, "--health-url", "http://127.0.0.1:1320/"})
	if code != 0 {
		t.Fatalf("exit %d\nstderr=%s", code, errOut)
	}
	if !strings.Contains(out, "health and smoke at http://127.0.0.1:1320\n") || strings.Contains(out, "on tailnet") {
		t.Fatalf("an explicit --health-url should be used as is, with no tailnet check:\n%s", out)
	}
}

// TestDeploySmokeFollowsDeployChecks checks that deploy smoke, given an environment,
// probes the backends its gateway YAML has keys for, as deploy run does, and that an
// explicit --smoke-chat-model still sends that one chat.
func TestDeploySmokeFollowsDeployChecks(t *testing.T) {
	root, config, _ := deployFixture(t)
	memKeyring(t) // keeps the developer's keyring out of the test.
	t.Setenv("POLYPUS_API_KEY", "client-key")
	t.Setenv(secrets.SourceEnvVar, "")
	t.Setenv("POLYPUS_SMOKE_PROVIDERS", "")
	t.Setenv("POLYPUS_SMOKE_SYSTEMONE", "")
	writeFiles(t, filepath.Dir(config), map[string]string{
		"gateway.yaml": "backends:\n  openrouter:\n    auth:\n      bearer_env: OPENROUTER_API_KEY\n    capabilities: [chat]\n    models:\n      allow: [\"google/gemini-2.5-flash\"]\n",
	})
	state := filepath.Join(root, "polypus-work")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, state, map[string]string{".env.deploy": "OPENROUTER_API_KEY=or\n"})

	var mu sync.Mutex
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			var body struct {
				Model string `json:"model"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			models = append(models, body.Model)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","choices":[{"message":{"content":"ok"}}]}`))
	}))
	t.Cleanup(srv.Close)

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"defaults follow deploy run", nil, "openrouter/google/gemini-2.5-flash"},
		{"explicit model wins", []string{"--smoke-chat-model", "openrouter/mistralai/mistral-small"}, "openrouter/mistralai/mistral-small"},
	} {
		mu.Lock()
		models = nil
		mu.Unlock()
		args := append([]string{"deploy", "smoke", "--config", config, "--health-url", srv.URL}, tc.args...)
		code, out, errOut := captureRun(args)
		mu.Lock()
		got := append([]string(nil), models...)
		mu.Unlock()
		if code != 0 || len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: exit %d models %v want [%s]\nstdout=%s\nstderr=%s", tc.name, code, got, tc.want, out, errOut)
		}
	}
}

// TestDeploySmokeReadsSwitchyardEnvLikeServe checks POLYPUS_SWITCHYARD goes through
// the same boolean parser serve uses, so true, yes and on count as on, and unset
// leaves --with-router off.
func TestDeploySmokeReadsSwitchyardEnvLikeServe(t *testing.T) {
	for raw, want := range map[string]bool{
		"":     false,
		"1":    true,
		"true": true,
		"yes":  true,
		"on":   true,
		"0":    false,
		"off":  false,
	} {
		t.Setenv("POLYPUS_SWITCHYARD", raw)
		cmd := newDeploySmokeCmd()
		if err := cmd.PreRunE(cmd, nil); err != nil {
			t.Fatalf("POLYPUS_SWITCHYARD=%q: %v", raw, err)
		}
		got, err := cmd.Flags().GetBool("with-router")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("POLYPUS_SWITCHYARD=%q: --with-router %v, want %v", raw, got, want)
		}
	}
}

// TestDeployFlagsRejectUnknownEnvWord checks each on/off variable behind a deploy
// flag refuses a word it does not know with a usage error (exit 2), instead of
// keeping the default.
func TestDeployFlagsRejectUnknownEnvWord(t *testing.T) {
	for env, cmd := range map[string]string{
		"POLYPUS_DEPLOY_SKIP_SMOKE":         "run",
		"POLYPUS_DEPLOY_SKIP_OVERLAY_PRUNE": "run",
		"POLYPUS_SWITCHYARD":                "smoke",
		"POLYPUS_SMOKE_SYSTEMONE":           "smoke",
		"POLYPUS_SMOKE_PROVIDERS":           "smoke",
	} {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, "maybe")
			code, _, errOut := captureRun([]string{"deploy", cmd})
			if code != 2 || !strings.Contains(errOut, env) {
				t.Fatalf("%s=maybe: exit %d, want 2 naming %s\nstderr=%s", env, code, env, errOut)
			}
		})
	}
}

// TestDeployFlagWinsOverEnvWord checks a flag the operator passes is not
// overwritten by its env variable.
func TestDeployFlagWinsOverEnvWord(t *testing.T) {
	t.Setenv("POLYPUS_DEPLOY_SKIP_SMOKE", "1")
	cmd := newDeployRunCmd()
	if err := cmd.Flags().Set("skip-smoke", "false"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.PreRunE(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := cmd.Flags().GetBool("skip-smoke"); err != nil || got {
		t.Fatal("a passed --skip-smoke must not be replaced by POLYPUS_DEPLOY_SKIP_SMOKE")
	}
}

func TestDeployRunFlagsApply(t *testing.T) {
	opts := deploy.Options{HealthURL: "https://polypus-work.corp.ts.net", Tailnet: "corp.ts.net"}
	deployRunFlags{
		dryRun: true, skipPull: true, skipSmoke: true, skipOverlayPrune: true, recreateHyperDXClickHouse: true,
		healthURL: "http://gw:1320/", smokeChatModel: "m",
		healthTimeout: time.Minute, smokeTimeout: 2 * time.Minute,
	}.apply(&opts)
	want := deploy.Options{
		DryRun: true, SkipPull: true, SkipSmoke: true, SkipOverlayPrune: true, RecreateHyperDXClickHouse: true,
		HealthURL: "http://gw:1320", SmokeChatModel: "m",
		HealthTimeout: time.Minute, SmokeTimeout: 2 * time.Minute,
	}
	if opts.DryRun != want.DryRun || opts.SkipPull != want.SkipPull || opts.SkipSmoke != want.SkipSmoke ||
		opts.SkipOverlayPrune != want.SkipOverlayPrune || opts.RecreateHyperDXClickHouse != want.RecreateHyperDXClickHouse ||
		opts.HealthURL != want.HealthURL || opts.Tailnet != "" ||
		opts.SmokeChatModel != want.SmokeChatModel || opts.HealthTimeout != want.HealthTimeout || opts.SmokeTimeout != want.SmokeTimeout {
		t.Fatalf("applied %+v", opts)
	}
	kept := deploy.Options{HealthURL: "https://polypus-work.corp.ts.net", Tailnet: "corp.ts.net"}
	deployRunFlags{}.apply(&kept)
	if kept.HealthURL != "https://polypus-work.corp.ts.net" || kept.Tailnet != "corp.ts.net" {
		t.Fatalf("no --health-url must keep the environment's URL and tailnet check: %+v", kept)
	}
}

func TestPromptSecretSource(t *testing.T) {
	for in, want := range map[string]secrets.Source{"s\n": secrets.SourceEnv, "keyring\n": secrets.SourceKeyring, "K": secrets.SourceKeyring} {
		var errOut strings.Builder
		got, err := promptSecretSource(strings.NewReader(in), &errOut)(&secrets.Conflict{App: "polypus-work", Name: "CF_ACCOUNT_ID"})
		if err != nil || got != want {
			t.Fatalf("answer %q: %q, %v; want %q", in, got, err, want)
		}
		if !strings.Contains(errOut.String(), "CF_ACCOUNT_ID is set in this shell and differs from keyring service polypus-work") {
			t.Fatalf("prompt %q", errOut.String())
		}
	}
	if _, err := promptSecretSource(strings.NewReader("maybe\n"), io.Discard)(&secrets.Conflict{}); err == nil {
		t.Fatal("expected an unknown answer refused")
	}
}

// TestDeployExportEnvConflictExits2 checks a shell secret that differs from the
// environment's keyring stops a headless run with exit 2, naming the flag and
// neither value.
func TestDeployExportEnvConflictExits2(t *testing.T) {
	_, config, _ := deployFixture(t)
	kr := memKeyring(t)
	withStdin(t, "")
	t.Setenv(secrets.SourceEnvVar, "")
	t.Setenv("TS_AUTHKEY", "tskey-auth-shell")
	t.Setenv("OPENROUTER_API_KEY", "sk-or-shell-"+strings.Repeat("s", 20))
	if err := kr.Set("polypus-work", "OPENROUTER_API_KEY", "sk-or-keyring-"+strings.Repeat("k", 20)); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := captureRun([]string{"deploy", "export-env", "--config", config})
	if code != 2 || !strings.Contains(errOut, "--secrets-from env|keyring") {
		t.Fatalf("exit %d, want 2 naming the flag\nstdout=%s\nstderr=%s", code, out, errOut)
	}
	if strings.Contains(out+errOut, "sk-or-") {
		t.Fatalf("a secret value was printed:\nstdout=%s\nstderr=%s", out, errOut)
	}
	code, out, errOut = captureRun([]string{"deploy", "export-env", "--config", config, "--secrets-from", "env"})
	if code != 0 || !strings.Contains(out, "OPENROUTER_API_KEY from shell (--secrets-from env)") {
		t.Fatalf("--secrets-from env: exit %d\nstdout=%s\nstderr=%s", code, out, errOut)
	}
}

func TestDeploySecretsFromRejectsUnknownSource(t *testing.T) {
	_, config, _ := deployFixture(t)
	t.Setenv(secrets.SourceEnvVar, "vault")
	code, _, errOut := captureRun([]string{"deploy", "export-env", "--config", config})
	if code != 2 || !strings.Contains(errOut, "want env or keyring") {
		t.Fatalf("exit %d stderr=%s", code, errOut)
	}
}

func TestSecretsConflictExitLeavesOtherErrors(t *testing.T) {
	other := errors.New("boom")
	if got := secretsConflictExit(newDeployRunCmd(), other); !errors.Is(got, other) {
		t.Fatalf("got %v, want the error unchanged", got)
	}
}
