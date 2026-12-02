package compose

import (
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/behaviorengineering/polypus/internal/deploy/execx"
	derrors "github.com/behaviorengineering/polypus/internal/errors"
)

func TestArgsProject(t *testing.T) {
	c := Client{Project: "polypus-work", ComposeFile: "/repo/docker-compose.deploy.yml", EnvFiles: []string{"/repo/.env.images", "/repo/.env.deploy"}}
	got := c.Args("exec", "-T", "gateway", "cat", "/x")
	want := []string{
		"compose", "-f", "/repo/docker-compose.deploy.yml", "-p", "polypus-work",
		"--env-file", "/repo/.env.images", "--env-file", "/repo/.env.deploy",
		"exec", "-T", "gateway", "cat", "/x",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("args %v\nwant %v", got, want)
	}
}

func TestArgsWithoutProject(t *testing.T) {
	got := Client{ComposeFile: "f.yml"}.Args("up", "-d")
	if want := []string{"compose", "-f", "f.yml", "up", "-d"}; !slices.Equal(got, want) {
		t.Fatalf("args %v want %v", got, want)
	}
}

func TestEnvironAddsEnvLast(t *testing.T) {
	t.Setenv("COMPOSE_PROFILES", "routers")
	env := Client{Env: []string{"COMPOSE_PROFILES="}}.Environ()
	if env[len(env)-1] != "COMPOSE_PROFILES=" {
		t.Fatalf("Env must come last so it wins over the process environment: %v", env[len(env)-1])
	}
	if os.Getenv("COMPOSE_PROFILES") != "routers" {
		t.Fatal("Environ must not change the process environment")
	}
}

func runErr(t *testing.T, script string) error {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The argv names "connection" and "daemon" on purpose: they must not count.
	return execx.RunContext(ctx, "sh", []string{"-c", script, "connection-daemon-timeout"}, nil)
}

func TestDockerExecRetryableByExitCodeAndStderr(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script string
		want   bool
	}{
		{"docker itself failed", "exit 125", true},
		{"registry throttled", "echo 'Error: toomanyrequests: rate limit' >&2; exit 1", true},
		{"tls timeout", "echo 'net/http: TLS handshake timeout' >&2; exit 1", true},
		{"command failed, argv mentions daemon", "echo 'service gateway failed' >&2; exit 1", false},
		{"silent failure", "exit 1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DockerExecRetryable(runErr(t, tc.script)); got != tc.want {
				t.Fatalf("retryable %v want %v", got, tc.want)
			}
		})
	}
	if DockerExecRetryable(errors.New("connection timeout from the daemon")) {
		t.Fatal("text with no docker run behind it is not retried")
	}
}

func TestPullManifestMissingReadsStderr(t *testing.T) {
	if !pullManifestMissing(runErr(t, "echo 'manifest unknown: ghcr.io/x:1' >&2; exit 1")) {
		t.Fatal("want manifest unknown in stderr detected")
	}
	if pullManifestMissing(runErr(t, "exit 1")) {
		t.Fatal("no stderr, no match")
	}
}

func TestProjectVolume(t *testing.T) {
	if got, want := ProjectVolume("polypus-work", "hyperdx_ch_data"), "polypus-work_hyperdx_ch_data"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestRemoveNamedVolumeIgnoresMissing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := Client{
		Run: func(_ context.Context, name string, args, _ []string) error {
			if name != "docker" || !slices.Equal(args, []string{"volume", "rm", "polypus-work_hyperdx_ch_data"}) {
				t.Fatalf("docker %s %v", name, args)
			}
			return &execx.RunError{
				Name:   "docker",
				Stderr: "Error: No such volume: polypus-work_hyperdx_ch_data",
				Err:    errors.New("exit status 1"),
			}
		},
	}
	if err := c.RemoveNamedVolume(ctx, "polypus-work_hyperdx_ch_data"); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveNamedVolumeRejectsOtherErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	want := &execx.RunError{Name: "docker", Stderr: "Error: volume is in use", Err: errors.New("exit status 1")}
	c := Client{
		Run: func(context.Context, string, []string, []string) error { return want },
	}
	err := c.RemoveNamedVolume(ctx, "polypus-work_hyperdx_ch_data")
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want the in-use error", err)
	}
}

func TestRemoveNamedVolumeEmptyName(t *testing.T) {
	c := Client{
		Run: func(context.Context, string, []string, []string) error {
			t.Fatal("must not run docker")
			return nil
		},
	}
	if err := c.RemoveNamedVolume(context.Background(), "  "); derrors.CodeOf(err) != derrors.CodeInvalid {
		t.Fatalf("err = %v, want CodeInvalid", err)
	}
}
