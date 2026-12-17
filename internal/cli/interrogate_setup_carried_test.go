package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #167: a setup given to prepare alone reaches verify, recheck and
// pin.  Before, they read only their own --setup and the project's
// default, so the rerun copies lacked the dependencies the adversaries'
// copies had, and real findings were dropped as runs that could not run.
func TestInterrogateVerify_TakesTheSetupPrepareWasGiven(t *testing.T) {
	root, id, _ := newEnvFixture(t)
	if err := os.Remove(filepath.Join(state.RecipeDir(root, id), "interrogate.json")); err != nil {
		t.Fatal(err)
	}
	run, err := executeInterrogatePrepareWith(root, id, 2, envSetup, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, a := range run.Adversaries {
			_ = os.RemoveAll(a.Copy)
		}
	})
	if run.Setup != envSetup {
		t.Fatalf("prepare must record the setup its copies ran, got %q", run.Setup)
	}
	reportEnvBug(t, root, id, run)

	verified, err := executeInterrogateVerifyWith(root, id, "", 30, io.Discard)
	if err != nil {
		t.Fatalf("verify with no --setup must run prepare's: %v", err)
	}
	f := verified.Findings[0]
	if f.Status != state.InterrogateReproduced || f.Verify.Setup != envSetup {
		t.Fatalf("the real bug reproduces under prepare's setup: %s %+v", f.Status, f.Verify)
	}

	_ = os.WriteFile(filepath.Join(root, "src", "relay.py"), []byte(fixedCode), 0644)
	after, err := executeInterrogateRecheckWith(root, id, "", 30, io.Discard)
	if err != nil || after.Findings[0].Status != state.InterrogateFixed {
		t.Fatalf("recheck with no --setup must run prepare's too: %v %+v", err, after.Findings[0])
	}
}

// The flag still wins over the recorded setup, and the project's default
// applies when neither is there.
func TestInterrogateSetup_Order(t *testing.T) {
	root, id := newBuildFixture(t)
	writeSetupSetting(t, root, "default-setup")
	run := &state.InterrogateRun{Setup: "recorded-setup"}
	for _, c := range []struct {
		flag string
		run  *state.InterrogateRun
		want string
	}{
		{"flag-setup", run, "flag-setup"},
		{"", run, "recorded-setup"},
		{"", &state.InterrogateRun{}, "default-setup"},
		{"", nil, "default-setup"},
	} {
		if got := interrogateSetup(root, id, c.flag, c.run); got != c.want {
			t.Errorf("interrogateSetup(%q, %+v) = %q, want %q", c.flag, c.run, got, c.want)
		}
	}
}
