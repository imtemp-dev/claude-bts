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
