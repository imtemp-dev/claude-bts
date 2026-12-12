package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/multica"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Every bts command and hook runs in this binary, so the phase observers
// registered here see every recipe phase change.  The feature store goes
// first: it is local and cheap, while the Multica notifier may wait on the
// network, and the Stop hook has 10 s in all.
func init() {
	state.AddPhaseObserver(feature.OnPhaseChange)
	state.AddPhaseObserver(multica.OnPhaseChange)
}

// createFeatureRecipe takes an item of a feature in this worktree: it claims
// the next attempt in the store, creates the recipe bound to it, and gives
// the attempt back if the create fails.
func createFeatureRecipe(root, featureID, itemID, typeFlag, topic string) (string, error) {
	c, err := feature.BeginClaim(feature.ClaimRequest{FeatureID: featureID, ItemID: itemID, Root: root, Type: typeFlag})
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			c.Abort()
		}
	}()
	if err := c.RestoreAmended(root); err != nil {
		return "", err
	}
	if topic == "" {
		topic = c.Item.Title
	}
	issue := ""
	if tc := multica.FindTaskContext(root); tc != nil {
		issue = tc.IssueID
	}
	var depNotes, depPresent []string
	id, err := executeRecipeCreateWith(root, c.RecipeType, topic, c.Amends, "", c.Express, func(id string, r *state.RecipeState) error {
		if err := c.Write(root, id, issue); err != nil {
			return fmt.Errorf("record the claim: %w", err)
		}
		c.Bind(r)
		depNotes, depPresent = c.AmendDeps(root, r)
		return nil
	})
	if err != nil {
		return "", err
	}
	for _, n := range depNotes {
		fmt.Fprintf(os.Stderr, "[bts] note: %s\n", n)
	}
	for _, target := range depPresent {
		_ = state.AppendChangelog(root, target, &state.ChangelogEntry{
			Action: "amended",
			Result: fmt.Sprintf("amended by %s: %s", id, state.TruncateRunes(topic, 160)),
		})
	}
	ok = true
	fmt.Fprintf(os.Stderr, "[bts] %s is attempt a%d (%s) of item %s of %s; read its context first: bts feature context %s %s\n",
		id, c.Attempt, c.Kind, c.Item.ID, c.Feature.ID, c.Feature.ID, c.Item.ID)
	if err := writeItemIntent(root, id, c.Feature.ID, c.Item.ID); err != nil {
		fmt.Fprintf(os.Stderr, "[bts] warning: intent.md was not written (%v); write it from the context, in the /bts-discover format, before `bts recipe confirm %s intent --by feature`\n", err, id)
	} else {
		fmt.Fprintf(os.Stderr, "[bts] intent.md holds the feature's confirmed intent for %s; record it with: bts recipe confirm %s intent --by feature\n", c.Item.ID, id)
	}
	if s := strings.TrimSpace(c.Feature.Setup); s != "" {
		fmt.Fprintf(os.Stderr, "[bts] the feature's setup makes a fresh checkout runnable; run it here first: %s\n", s)
	}
	return id, nil
}

// writeItemIntent gives a feature item's new recipe its intent.md, made
// from the feature's confirmed intent and the item (bts #45, #92): the
// brief's `bts recipe confirm <recipe> intent --by feature` needs one, and
// each worker used to write it by hand.  An intent.md already there is
// kept.
func writeItemIntent(root, recipeID, featureID, itemID string) error {
	doc, err := feature.ItemIntent(featureID, itemID, recipeID)
	if err != nil {
		return err
	}
	path := filepath.Join(state.RecipeDir(root, recipeID), "intent.md")
	fh, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := fh.WriteString(doc); err != nil {
		_ = fh.Close()
		return err
	}
	return fh.Close()
}
