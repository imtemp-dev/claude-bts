package hook

import (
	"fmt"
	"slices"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// ruleThreeBlock is rule 3's block at a completion marker: what is stale,
// how to put back a verified document that is gone (issue #199), and for
// one that changed, reverify (the rest of the block); done ends a block
// whose documents are all gone.
func ruleThreeBlock(root, recipeID string, dirty []string, reverify, done string) string {
	missing := state.MissingVerifiedDocs(root, recipeID, dirty)
	next := done
	if slices.ContainsFunc(dirty, func(d string) bool { return !slices.Contains(missing, d) }) {
		next = reverify
	}
	return fmt.Sprintf("%s. Rule 3: every modification requires /bts-verify.%s %s",
		state.DescribeDirty(root, recipeID, dirty), engine.RestoreMissingDocs(root, recipeID, dirty), next)
}
