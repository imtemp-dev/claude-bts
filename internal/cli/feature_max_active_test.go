package cli

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// bts #147: `bts feature max-active` sets and prints the limit, 0 clears
// it, and a value that is not a whole number of 0 or more is refused.
func TestFeatureMaxActive_SetPrintClear(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, fid, _ := chainedFeature(t, "local/max-active")
	t.Chdir(t.TempDir())
	if out, err := runOutput(t, featureMaxActiveCmd, "feature", "max-active", fid, "2"); err != nil || out != "" {
		t.Fatalf("max-active 2: %v, stdout %q", err, out)
	}
	if out, err := runOutput(t, featureMaxActiveCmd, "feature", "max-active", fid); err != nil || strings.TrimSpace(out) != "2" {
		t.Fatalf("max-active prints the limit: %q, %v", out, err)
	}
	for _, bad := range []string{"-1", "two"} {
		if _, err := runOutput(t, featureMaxActiveCmd, "feature", "max-active", fid, bad); err == nil {
			t.Errorf("max-active %s must be refused", bad)
		}
	}
	if _, err := runOutput(t, featureMaxActiveCmd, "feature", "max-active", fid, "0"); err != nil {
		t.Fatal(err)
	}
	if out, _ := runOutput(t, featureMaxActiveCmd, "feature", "max-active", fid); strings.TrimSpace(out) != "0" {
		t.Errorf("0 clears the limit: %q", out)
	}
}

// bts #147: feature status names the limit and what it queues, in text
// and in --json.
func TestFeatureStatus_ShowsTheQueue(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	dir, fid, _ := chainedFeature(t, "local/max-active-status")
	title, typ := "four", "build"
	if _, err := feature.AddItem(dir, feature.ItemSpec{Title: &title, Type: &typ}); err != nil {
		t.Fatal(err)
	}
	if _, err := feature.Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := feature.SetMaxActive(dir, 1); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	out, err := runOutput(t, featureStatusCmd, "feature", "status", fid)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Max active: 1 items in flight at once; in flight now: none", "queued: 1 of 1 slots in use (starting: i1)"} {
		if !strings.Contains(out, want) {
			t.Errorf("status must show %q:\n%s", want, out)
		}
	}
	// The flag stays set on the shared command, so later tests' status runs
	// would print JSON.
	t.Cleanup(func() { _ = featureStatusCmd.Flags().Set("json", "false") })
	js, err := runOutput(t, featureStatusCmd, "feature", "status", fid, "--json")
	if err != nil || !strings.Contains(js, `"max_active": 1`) || !strings.Contains(js, `"waits": "queued: 1 of 1 slots in use`) {
		t.Errorf("status --json must carry max_active and waits: %v\n%s", err, js)
	}
}
