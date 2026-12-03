package cli

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func captureRun(args []string) (int, string, string) {
	return captureWith(Run, args)
}

// captureWith runs a CLI entry point with stdout and stderr captured.
func captureWith(run func([]string) int, args []string) (int, string, string) {
	oldOut := os.Stdout
	oldErr := os.Stderr
	rOut, wOut, _ := os.Pipe()
	rErr, wErr, _ := os.Pipe()
	os.Stdout = wOut
	os.Stderr = wErr
	code := run(args)
	_ = wOut.Close()
	_ = wErr.Close()
	os.Stdout = oldOut
	os.Stderr = oldErr
	var outBuf, errBuf bytes.Buffer
	_, _ = io.Copy(&outBuf, rOut)
	_, _ = io.Copy(&errBuf, rErr)
	return code, outBuf.String(), errBuf.String()
}

func TestCommandsUseRunEOnly(t *testing.T) {
	root := newRoot()
	for _, cmd := range polypusCommands(root) {
		if cmd.Name() == "help" {
			continue
		}
		if cmd.Run != nil {
			t.Fatalf("command %q sets Run; use RunE only", cmd.CommandPath())
		}
		if cmd.RunE == nil {
			t.Fatalf("command %q missing RunE", cmd.CommandPath())
		}
	}
}

func TestCommandTreeNames(t *testing.T) {
	root := newRoot()
	wantRoot := []string{
		"version", "processes", "init", "secret", "serve", "switchyard-render", "admin-key", "rollup", "deploy",
	}
	gotRoot := commandNames(root.Commands())
	if !sameSet(gotRoot, wantRoot) {
		t.Fatalf("root commands: got %v want %v", gotRoot, wantRoot)
	}
	secret := root.Commands()[indexOf(root.Commands(), "secret")]
	wantSecret := []string{"set"}
	if !sameSet(commandNames(secret.Commands()), wantSecret) {
		t.Fatalf("secret children: got %v want %v", commandNames(secret.Commands()), wantSecret)
	}
	adminKey := root.Commands()[indexOf(root.Commands(), "admin-key")]
	wantAdmin := []string{"list", "generate", "rotate", "delete"}
	if !sameSet(commandNames(adminKey.Commands()), wantAdmin) {
		t.Fatalf("admin-key children: got %v want %v", commandNames(adminKey.Commands()), wantAdmin)
	}
	deployCmd := root.Commands()[indexOf(root.Commands(), "deploy")]
	wantDeploy := []string{"init", "run", "smoke", "smoke-collector", "verify-images", "export-env", "client-key", "secret"}
	if !sameSet(commandNames(deployCmd.Commands()), wantDeploy) {
		t.Fatalf("deploy children: got %v want %v", commandNames(deployCmd.Commands()), wantDeploy)
	}
}

func TestAgentGuideListsLeaves(t *testing.T) {
	guide := agentOperatingGuide(newRoot())
	for _, needle := range []string{
		"init",
		"secret set",
		"admin-key list",
		"admin-key generate",
		"deploy run",
		"deploy export-env",
		"deploy secret set",
		"serve",
		"version",
	} {
		if !strings.Contains(guide, needle) {
			t.Fatalf("guide missing %q\n%s", needle, guide)
		}
	}
}

// TestAgentGuideNamesRunnableCommands checks every command line the guide prints
// is a leaf an agent can run, not a parent that prints help and exits 2.
func TestAgentGuideNamesRunnableCommands(t *testing.T) {
	root := newRoot()
	for _, leaf := range guideLeaves(root) {
		if len(visibleSubcommands(leaf)) > 0 {
			t.Errorf("guide lists %q, which has subcommands", leaf.CommandPath())
		}
	}
	guide := agentOperatingGuide(root)
	for _, line := range strings.Split(guide, "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "deploy" && f[1] == "secret" && (len(f) < 3 || f[2] != "set") {
			t.Fatalf("guide lists deploy secret without its verb: %q", line)
		}
	}
	if !strings.Contains(guide, "except serve takes --dry-run") {
		t.Fatalf("guide must say serve has no --dry-run\n%s", guide)
	}
}

func TestRunBareExit0(t *testing.T) {
	code, out, _ := captureRun(nil)
	if code != 0 {
		t.Fatalf("exit %d want 0", code)
	}
	if !strings.Contains(out, "ROLE & BOUNDARIES") {
		t.Fatalf("stdout missing ROLE & BOUNDARIES: %q", out)
	}
	if !strings.Contains(out, "COMMANDS BY RISK") {
		t.Fatalf("stdout missing COMMANDS BY RISK: %q", out)
	}
}

func TestRunHelpListsInitSecret(t *testing.T) {
	code, out, errOut := captureRun([]string{"help"})
	combined := out + errOut
	if code != 0 {
		t.Fatalf("exit %d want 0", code)
	}
	if !strings.Contains(combined, "init") || !strings.Contains(combined, "secret") {
		t.Fatalf("help missing init/secret: stdout=%q stderr=%q", out, errOut)
	}
}

func TestRunUnknownExit2(t *testing.T) {
	code, _, _ := captureRun([]string{"not-a-cmd"})
	if code != 2 {
		t.Fatalf("exit %d want 2", code)
	}
}

func TestProcessesPrintFlagNotUnknown(t *testing.T) {
	code, out, errOut := captureRun([]string{"processes", "--print", "mlx"})
	combined := out + errOut
	if strings.Contains(combined, "unknown flag") {
		t.Fatalf("processes --print mlx should reach legacy parser: %q", combined)
	}
	// Without POLYPUS_CONFIG in test env, exit may be 3 (mlx unset) or 0/1 with config.
	if code == 2 && strings.Contains(errOut, "unknown") {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
}

func TestRunVersion(t *testing.T) {
	code, out, _ := captureRun([]string{"version"})
	if code != 0 {
		t.Fatalf("exit %d want 0", code)
	}
	if !strings.Contains(out, "polypus ") {
		t.Fatalf("stdout %q", out)
	}
}

func commandNames(cmds []*cobra.Command) []string {
	var names []string
	for _, c := range cmds {
		if c.Name() == "help" {
			continue
		}
		names = append(names, c.Name())
	}
	return names
}

func indexOf(cmds []*cobra.Command, name string) int {
	for i, c := range cmds {
		if c.Name() == name {
			return i
		}
	}
	return -1
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	am := make(map[string]int)
	for _, s := range a {
		am[s]++
	}
	for _, s := range b {
		am[s]--
		if am[s] < 0 {
			return false
		}
	}
	for _, n := range am {
		if n != 0 {
			return false
		}
	}
	return true
}

func TestSubcommandHelpShowsRealFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"init", "--help"}, []string{"--force", "--dry-run"}},
		{[]string{"switchyard-render", "--help"}, []string{"--out", "--dry-run"}},
		{[]string{"secret", "set", "--help"}, []string{"--stdin", "--dry-run"}},
		{[]string{"admin-key", "generate", "--help"}, []string{"--name", "--yes", "--dry-run", "--json"}},
		{[]string{"deploy", "run", "--help"}, []string{"--recreate-hyperdx-clickhouse", "--dry-run"}},
	} {
		code, out, errOut := captureRun(tc.args)
		for _, w := range tc.want {
			if code != 0 || !strings.Contains(out+errOut, w) {
				t.Errorf("polypus %v: exit %d, missing %s in %q", tc.args, code, w, out+errOut)
			}
		}
	}
}

func TestUnknownCommandSaysSo(t *testing.T) {
	code, _, errOut := captureRun([]string{"bogus"})
	if code != 2 || !strings.Contains(errOut, `unknown command "bogus"`) || !strings.Contains(errOut, "polypus help") {
		t.Fatalf("exit %d stderr %q", code, errOut)
	}
}

func TestInitDryRunWritesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home+"/config")
	code, out, errOut := captureRun([]string{"init", "--dry-run"})
	if code != 0 || !strings.Contains(out, "dry-run: would write") {
		t.Fatalf("exit %d stdout %q stderr %q", code, out, errOut)
	}
	if entries, _ := os.ReadDir(home + "/config"); len(entries) != 0 {
		t.Fatalf("dry-run wrote files: %v", entries)
	}
}
