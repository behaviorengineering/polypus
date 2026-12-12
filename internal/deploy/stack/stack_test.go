package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestSharedFilesMatchRepoRoot fails when the embedded copies drift from the files
// local serve uses at the repository root.
func TestSharedFilesMatchRepoRoot(t *testing.T) {
	for name, embedded := range map[string][]byte{"otelcol.config.yaml": otelcolConfig, "images.env": imagePins} {
		root, err := os.ReadFile(filepath.Join("..", "..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(root, embedded) {
			t.Fatalf("internal/deploy/stack/%s drifted from the repository root's; run go tool task sync-deploy-stack", name)
		}
	}
}

func TestOtelcolHyperDXExporterUsesOTLPHTTP4318(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "otelcol.config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Exporters map[string]struct {
			Endpoint string `yaml:"endpoint"`
		} `yaml:"exporters"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := doc.Exporters["otlp_http/hyperdx"].Endpoint
	if got != "http://hyperdx:4318" {
		t.Fatalf("otlp_http/hyperdx endpoint %q, want http://hyperdx:4318 (ClickStack OTLP HTTP; 4320 is OpAMP)", got)
	}
}

func TestDeployComposeHyperDXHealthcheckOTLP4318(t *testing.T) {
	var doc struct {
		Services map[string]struct {
			Healthcheck struct {
				Test []string `yaml:"test"`
			} `yaml:"healthcheck"`
			DependsOn map[string]struct {
				Condition string `yaml:"condition"`
			} `yaml:"depends_on"`
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeFile, &doc); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(doc.Services["hyperdx"].Healthcheck.Test, " ")
	if !strings.Contains(got, "127.0.0.1/4318") {
		t.Fatalf("deploy hyperdx healthcheck %q, want a probe of 127.0.0.1/4318", got)
	}
	if cond := doc.Services["otelcol"].DependsOn["hyperdx"].Condition; cond != "service_healthy" {
		t.Fatalf("deploy otelcol depends_on hyperdx condition %q, want service_healthy", cond)
	}
	if got := doc.Services["hyperdx"].Environment["HYPERDX_OTEL_EXPORTER_TABLES_TTL"]; !strings.Contains(got, "HYPERDX_OTEL_EXPORTER_TABLES_TTL") {
		t.Fatalf("deploy hyperdx TTL env %q, want HYPERDX_OTEL_EXPORTER_TABLES_TTL", got)
	}
}

func TestDockerComposeHyperDXHealthcheckOTLP4318(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]struct {
			Healthcheck struct {
				Test []string `yaml:"test"`
			} `yaml:"healthcheck"`
			DependsOn map[string]struct {
				Condition string `yaml:"condition"`
			} `yaml:"depends_on"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(doc.Services["hyperdx"].Healthcheck.Test, " ")
	if !strings.Contains(got, "127.0.0.1/4318") {
		t.Fatalf("hyperdx healthcheck %q, want a probe of 127.0.0.1/4318", got)
	}
	if cond := doc.Services["otelcol"].DependsOn["hyperdx"].Condition; cond != "service_healthy" {
		t.Fatalf("otelcol depends_on hyperdx condition %q, want service_healthy", cond)
	}
}

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "polypus-work")
	compose, err := Write(dir)
	if err != nil {
		t.Fatal(err)
	}
	if compose != filepath.Join(dir, composeFileName) {
		t.Fatalf("compose path %q", compose)
	}
	for name := range files {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() == 0 {
			t.Fatalf("%s is empty", name)
		}
	}
	// A second deploy rewrites the same files.
	if _, err := Write(dir); err != nil {
		t.Fatal(err)
	}
}

// TestGatewayLoadsKeysFromEnvFile fails when the gateway service goes back to a
// hand-written list of backend keys, which drops any key the list forgets.
func TestGatewayLoadsKeysFromEnvFile(t *testing.T) {
	var doc struct {
		Services map[string]struct {
			EnvFile     []string          `yaml:"env_file"`
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeFile, &doc); err != nil {
		t.Fatal(err)
	}
	gateway, ok := doc.Services["gateway"]
	if !ok {
		t.Fatal("compose file has no gateway service")
	}
	if !slices.Contains(gateway.EnvFile, ".env.gateway") {
		t.Fatalf("gateway env_file = %v, want .env.gateway", gateway.EnvFile)
	}
	for name := range gateway.Environment {
		if strings.HasSuffix(name, "_API_KEY") || name == "CF_ACCOUNT_ID" {
			t.Errorf("gateway environment lists %s; backend keys belong in .env.gateway", name)
		}
	}
}

// TestPhoenixAuthDisabled fails when deploy Phoenix drops PHOENIX_ENABLE_AUTH=false.
// Phoenix 21+ Docker binds ::, so auth turns on unless the compose file turns it off.
func TestPhoenixAuthDisabled(t *testing.T) {
	var doc struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeFile, &doc); err != nil {
		t.Fatal(err)
	}
	phoenix, ok := doc.Services["phoenix"]
	if !ok {
		t.Fatal("compose file has no phoenix service")
	}
	if got := phoenix.Environment["PHOENIX_ENABLE_AUTH"]; got != "false" {
		t.Fatalf("phoenix PHOENIX_ENABLE_AUTH=%q, want false", got)
	}
}

// TestGatewayPhoenixBaseURLFromDeployEnv fails when the gateway drops the
// deploy-owned Phoenix URL, which is what fills Settings → Models custom rows.
func TestGatewayPhoenixBaseURLFromDeployEnv(t *testing.T) {
	var doc struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeFile, &doc); err != nil {
		t.Fatal(err)
	}
	gateway, ok := doc.Services["gateway"]
	if !ok {
		t.Fatal("compose file has no gateway service")
	}
	got := gateway.Environment["PHOENIX_BASE_URL"]
	if !strings.Contains(got, "POLYPUS_DEPLOY_PHOENIX_BASE_URL") {
		t.Fatalf("gateway PHOENIX_BASE_URL=%q, want POLYPUS_DEPLOY_PHOENIX_BASE_URL", got)
	}
	hdx := gateway.Environment["HYPERDX_BASE_URL"]
	if !strings.Contains(hdx, "POLYPUS_DEPLOY_HYPERDX_BASE_URL") {
		t.Fatalf("gateway HYPERDX_BASE_URL=%q, want POLYPUS_DEPLOY_HYPERDX_BASE_URL", hdx)
	}
}

// TestStackFileModes checks the collector configs the containers read are 0644 and
// every other stack file 0600, also when an earlier deploy left them 0600.
func TestStackFileModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "polypus-work")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	// An earlier deploy wrote every file 0600.
	for name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Write(dir); err != nil {
		t.Fatal(err)
	}
	want := map[string]os.FileMode{
		composeFileName:              0o600,
		"hyperdx.custom.config.yaml": 0o644,
		"otelcol.config.yaml":        0o644,
	}
	if len(want) != len(files) {
		t.Fatalf("the test lists %d files, the stack writes %d", len(want), len(files))
	}
	for name, mode := range want {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Errorf("%s mode %o, want %o", name, got, mode)
		}
	}
}

// TestReadableFilesHoldNoSecrets fails when a world-readable stack file starts to
// reference env values (${VAR}), the usual first step towards carrying a credential,
// so its mode is reviewed before the change lands.
func TestReadableFilesHoldNoSecrets(t *testing.T) {
	for name := range readableFiles {
		data, ok := files[name]
		if !ok {
			t.Fatalf("%s is marked readable but the stack does not write it", name)
		}
		if strings.Contains(string(data), "${") {
			t.Errorf("%s holds a ${VAR} placeholder; keep it 0600 or move the value out", name)
		}
	}
}
