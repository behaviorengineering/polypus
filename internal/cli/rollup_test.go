package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRollupShowMissingDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.sqlite")
	t.Setenv("POLYPUS_ROLLUP_DB", path)
	code, out, errOut := captureRun([]string{"rollup", "show", "--json"})
	if code == 0 {
		t.Fatalf("exit 0 stdout=%q stderr=%q", out, errOut)
	}
	got := out + errOut
	if !strings.Contains(got, "rollup database missing") {
		t.Fatalf("want missing-db message, got stdout=%q stderr=%q", out, errOut)
	}
	if strings.Contains(got, "goroutine") || strings.Contains(got, "panic:") {
		t.Fatalf("stack dump on missing db: %q", got)
	}
}
