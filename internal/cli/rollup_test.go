package cli

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/behaviorengineering/polypus/internal/rollup"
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

func TestRollupSeed(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "state", "polypus", "rollup.sqlite")
	t.Setenv("POLYPUS_ROLLUP_DB", nested)

	code, _, errOut := captureRun([]string{"rollup", "seed", "--days", "7"})
	if code != 0 {
		t.Fatalf("seed exit %d stderr=%q", code, errOut)
	}
	code, out, errOut := captureRun([]string{"rollup", "show", "--json", "--days", "7"})
	if code != 0 {
		t.Fatalf("show exit %d stderr=%q", code, errOut)
	}
	var rows []rollup.DaySnapshot
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("json: %v\nout=%q", err, out)
	}
	if len(rows) != 7 {
		t.Fatalf("days %d want 7", len(rows))
	}

	code, out, _ = captureRun([]string{"rollup", "--help"})
	if code != 0 || !strings.Contains(out, "seed") {
		t.Fatalf("help missing seed: code=%d out=%q", code, out)
	}
}
