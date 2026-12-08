package hook

import (
	"fmt"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// featureCoordinatorHint tells a session that starts or resumes in Orca,
// in the worktree a feature's Orca run is coordinated from, how to take
// the run back: Orca wakes only the session bound to it, and this one
// holds none yet (#36).  A compacted or cleared session keeps its binding,
// so it gets no hint.  Neither does a worker's worktree, which holds a
// feature-bound recipe of its own.  It reads the store only: no Orca call,
// so the session start stays fast, and it never binds, which could take
// the run from a coordinator still running in this worktree.
func featureCoordinatorHint(root, source string) string {
	if source != "startup" && source != "resume" {
		return ""
	}
	if !inOrca() {
		return ""
	}
	recipes, _ := state.ListRecipes(root)
	for _, r := range recipes {
		if r.Feature != "" {
			return ""
		}
	}
	var lines []string
	for _, c := range feature.CoordinatedFrom(root) {
		lines = append(lines, fmt.Sprintf("[bts] Feature %s runs its items on Orca from this worktree (run %s). "+
			"If this session coordinates it, run /bts-feature-orca %s; it rebinds the run first.", c.ID, c.Run, c.ID))
	}
	return strings.Join(lines, "\n")
}
