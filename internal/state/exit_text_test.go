package state

import "testing"

func TestExitText(t *testing.T) {
	if got := ExitText(137, true); got != "exit=137 (timed out)" {
		t.Errorf("timed out: %q", got)
	}
	if got := ExitText(1, false); got != "exit=1" {
		t.Errorf("ended: %q", got)
	}
}
