package engine

import (
	"bytes"
	"fmt"
	"strings"
)

// CouldNotRun reports why a failed run says nothing about the code it was
// meant to test: it stopped before its own test or assertion, so it is no
// verdict either way and is not to be recorded as one.  The signs are a
// missing dependency (MissingDependency) and, when the caller knows the
// text the run prints once it fails at its test (expect: the test's id, an
// assertion's message), that text absent from the output, as a database
// reset or a page load that failed first leaves it (bts #34, #90, #94).
// A run that passed or timed out is read as it is.  "" when the run
// reached its test, or nothing tells.
func CouldNotRun(output []byte, exitCode int, timedOut bool, expect string) string {
	if exitCode == 0 || timedOut {
		return ""
	}
	if why := MissingDependency(output, exitCode); why != "" {
		return why
	}
	if e := strings.TrimSpace(expect); e != "" && !bytes.Contains(output, []byte(e)) {
		return fmt.Sprintf("exit %d, and its output never shows %q", exitCode, e)
	}
	return ""
}
