package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// promptTextExts are the file types a model reads as instructions: skill
// and knowledge files, prompt templates.  A guard there is model behaviour.
var promptTextExts = map[string]bool{".md": true, ".mdx": true, ".txt": true, ".prompt": true, ".j2": true, ".jinja": true, ".jinja2": true}

// PromptGuardedInvariants returns the invariants, sorted, whose mutation
// broke only prompt text: the guard is words a model is told, so the
// falsifier that caught the mutation read those words, and only a model
// run shows the behaviour (trial problem #111).
func PromptGuardedInvariants(ev *state.BuildEvidence) []string {
	if ev == nil {
		return nil
	}
	var out []string
	for id, f := range ev.Falsifiers {
		// A retired invariant is no longer claimed, so it needs no journey
		// (bts #28).
		if f == nil || f.IsRetired() || f.Mutation == nil || len(f.Mutation.Files) == 0 {
			continue
		}
		prompt := true
		for _, p := range f.Mutation.Files {
			if !promptTextExts[strings.ToLower(filepath.Ext(p))] {
				prompt = false
				break
			}
		}
		if prompt {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// CheckBehaviourObserved is app_proven's half for model behaviour: every
// prompt-guarded invariant is named by a planned journey
// (`bts prove plan --journey X --inv INV-...`), so that CheckAppProven's
// demand that each journey be driven on the current code, or deferred
// with an owner, covers it.  It returns "" when that holds.
func CheckBehaviourObserved(rec *state.ProveRecord, ev *state.BuildEvidence, recipeID string) string {
	guarded := PromptGuardedInvariants(ev)
	if len(guarded) == 0 {
		return ""
	}
	observed := map[string]bool{}
	if rec != nil {
		for _, j := range rec.Journeys {
			for _, inv := range j.Invariants {
				observed[inv] = true
			}
		}
	}
	var missing []string
	for _, inv := range guarded {
		if !observed[inv] {
			missing = append(missing, inv)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("%s %s guarded by prompt text (each mutation edited only %s), so its test read the words, not the behaviour. "+
		"Name each on a journey that drives the model through it on synthetic inputs: `bts prove plan %s --journey <name> --inv %s`, "+
		"then drive that journey, or defer it with an owner.",
		strings.Join(missing, ", "), pluralIs(len(missing)), "skill or prompt files", recipeID, strings.Join(missing, ","))
}

func pluralIs(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// CheckAppProven is gate app_proven: the recipe planned the user journeys
// it touches, and each was driven through the real app on the current
// code with its evidence left behind, or deferred with a reason and an
// owner; or the change was recorded as having no user-facing surface.
// It returns "" when the gate is met.
func CheckAppProven(rec *state.ProveRecord, currentHash, recipeID string) string {
	return CheckAppProvenAt("", rec, currentHash, recipeID)
}

// JourneyFreshness is how a driven journey stands against the code now:
// Stale (with the changed files when known), or Kept: fresh only because
// its file list leaves out the files that changed, which the user has not
// said need no new drive (bts #271).
type JourneyFreshness struct {
	Stale   bool
	Changed []string // the files that changed, when the drive kept them
	Kept    []string // changed files its list leaves out, not yet kept by the user, sorted
}

// JourneyStale judges a driven journey against the code hash now.  An
// unchanged hash is fresh.  A journey with no file list, or one whose
// drive kept no per-file record (one from before, or root ""), is stale
// on any change, as before.  With a list, it is stale when a listed file
// changed (a listed file the drive did not record counts as changed);
// otherwise the changed files outside the list that the user's recorded
// word does not cover in their state now make it Kept.  A list put on
// after its drive counts from the next one.  A change
// the stored files do not show (the code's file list itself changed)
// makes it stale.
func JourneyStale(root, recipeID string, j *state.Journey, currentHash string) JourneyFreshness {
	if j == nil || j.Run == nil || currentHash == "" || j.Run.CodeHash == currentHash {
		return JourneyFreshness{}
	}
	if root == "" || len(j.RunFiles) == 0 {
		return JourneyFreshness{Stale: true}
	}
	changed := FilesChangedSince(root, j.RunFiles)
	// A file the code covers now that the drive did not record: nothing
	// says the drive saw it, so its list cannot keep the drive past it.
	var added []string
	for _, f := range CodeFiles(root, recipeID) {
		if _, ok := j.RunFiles[f]; !ok {
			added = append(added, f)
		}
	}
	if len(added) > 0 {
		return JourneyFreshness{Stale: true, Changed: append(changed, added...)}
	}
	// A list put on after the drive did not shape it, so it counts from
	// the next drive (bts #331).
	if len(j.Files) == 0 || j.FilesPending || len(changed) == 0 {
		return JourneyFreshness{Stale: true, Changed: changed}
	}
	// The files that guard a prompt-guarded invariant the journey observes
	// count as listed: only a drive shows the model following them, and no
	// word stands in for it (trial problem #111).
	listed := map[string]bool{}
	for _, f := range append(append([]string{}, j.Files...), promptGuardFiles(root, recipeID, j)...) {
		listed[f] = true
	}
	var listedChanged []string
	var outside []string
	for _, f := range changed {
		if listed[f] {
			listedChanged = append(listedChanged, f)
		} else {
			outside = append(outside, f)
		}
	}
	if len(listedChanged) > 0 {
		sort.Strings(listedChanged)
		return JourneyFreshness{Stale: true, Changed: listedChanged}
	}
	// The user's earlier word answers the files it covers in their state
	// now; only the rest is asked about again (bts #330).
	var open []string
	for _, f := range outside {
		if j.Kept == nil || !keptCovers(root, j.Kept, []string{f}) {
			open = append(open, f)
		}
	}
	if len(open) == 0 {
		return JourneyFreshness{}
	}
	sort.Strings(open)
	return JourneyFreshness{Kept: open}
}

// KeepStateID is a short id for the state of the files a kept journey's
// question names: `bts prove keep` takes it back and refuses when the
// files moved after the user was asked (bts #330).  A file that cannot be
// read counts by its name alone.
func KeepStateID(root string, files []string) string {
	sorted := append([]string{}, files...)
	sort.Strings(sorted)
	h := sha256.New()
	for _, f := range sorted {
		fh, _ := state.FileHashAt(root, f)
		fmt.Fprintf(h, "%s\x00%s\n", f, fh)
	}
	return hex.EncodeToString(h.Sum(nil))[:8]
}

// promptGuardFiles are the files the mutations of the prompt-guarded
// invariants a journey observes edited: its guard is those words.
func promptGuardFiles(root, recipeID string, j *state.Journey) []string {
	if len(j.Invariants) == 0 {
		return nil
	}
	ev, err := state.LoadBuildEvidence(root, recipeID)
	if err != nil || ev == nil {
		return nil
	}
	guarded := map[string]bool{}
	for _, id := range PromptGuardedInvariants(ev) {
		guarded[id] = true
	}
	var out []string
	for _, inv := range j.Invariants {
		if f := ev.Falsifiers[inv]; guarded[inv] && f != nil && f.Mutation != nil {
			for _, p := range f.Mutation.Files {
				out = append(out, filepath.ToSlash(filepath.Clean(p)))
			}
		}
	}
	return out
}

// keptCovers reports whether the user's word covers each file, in the
// state it has now.
func keptCovers(root string, k *state.KeptDrive, files []string) bool {
	for _, f := range files {
		h, err := state.FileHashAt(root, f)
		if err != nil || k.Files[f] != h {
			return false
		}
	}
	return true
}

// CheckAppProvenAt is CheckAppProven that reads the project at root to tell
// which files changed since each drive (bts #271).
func CheckAppProvenAt(root string, rec *state.ProveRecord, currentHash, recipeID string) string {
	if rec == nil {
		return fmt.Sprintf("No drive record. Plan the user journeys this change touches from the project's verify-<app> skill "+
			"(/bts-prove %s; /bts-verification-skill makes one if the project has none), or record "+
			"`bts prove plan %s --no-surface \"<reason>\"` for a change with nothing a user drives.", recipeID, recipeID)
	}
	if strings.TrimSpace(rec.NoSurface) != "" {
		return ""
	}
	if len(rec.Journeys) == 0 {
		return fmt.Sprintf("No journeys planned. Run `bts prove plan %s --journey <name>` for each user path this change touches.", recipeID)
	}
	names := make([]string, 0, len(rec.Journeys))
	for n := range rec.Journeys {
		names = append(names, n)
	}
	sort.Strings(names)
	var undriven, failing, timedOut, moved, stale, kept []string
	for _, n := range names {
		j := rec.Journeys[n]
		switch {
		case j.Deferred != nil:
			continue
		case j.Run == nil:
			undriven = append(undriven, n)
		case j.Run.TimedOut:
			// The drive never finished, so its checks say nothing (bts #224).
			timedOut = append(timedOut, n)
		case j.Run.CodeHashAtStart != "" && passedButForMovedCode(j):
			// The drive passed, but the code changed under it, so it
			// proves neither version; the app and the drive are fine
			// (bts #166).
			moved = append(moved, n)
		case !j.Passed():
			failing = append(failing, n)
		default:
			switch fr := JourneyStale(root, recipeID, j, currentHash); {
			case fr.Stale && len(fr.Changed) > 0:
				stale = append(stale, fmt.Sprintf("%s (%s)", n, strings.Join(fr.Changed, ", ")))
			case fr.Stale:
				stale = append(stale, n)
			case len(fr.Kept) > 0:
				kept = append(kept, fmt.Sprintf("%s (%s; state %s)", n, strings.Join(fr.Kept, ", "), KeepStateID(root, fr.Kept)))
			}
		}
	}
	var parts []string
	if len(undriven) > 0 {
		parts = append(parts, fmt.Sprintf("%s not driven", strings.Join(undriven, ", ")))
	}
	if len(failing) > 0 {
		parts = append(parts, fmt.Sprintf("%s failed, recorded no passing checks, or left evidence missing (see `bts prove status`)", strings.Join(failing, ", ")))
	}
	if len(timedOut) > 0 {
		parts = append(parts, fmt.Sprintf("%s %s: drive it again, with a larger --timeout if it waits for a device or lane", strings.Join(timedOut, ", "), state.TimedOutText))
	}
	if len(moved) > 0 {
		parts = append(parts, fmt.Sprintf("the code changed while %s was driven, so the drive proves neither version: "+
			"drive it again without editing the recipe's code files meanwhile", strings.Join(moved, ", ")))
	}
	if len(stale) > 0 {
		parts = append(parts, fmt.Sprintf("the code changed after %s was driven", strings.Join(stale, ", ")))
	}
	if len(kept) > 0 {
		parts = append(parts, fmt.Sprintf("files outside its list changed after %s was driven: when a listed file reaches a changed one "+
			"(imports it, or shares its style, config, route or strings), widen the list with `bts prove plan %s --journey <name> --files <changed files>` and drive it again; "+
			"otherwise drive it again, or tell the user how you know the change does not reach it and, when they say it need not be driven, "+
			"record their words with `bts prove keep %s --journey <name> --state <state> --answer \"<their words>\"`",
			strings.Join(kept, "; "), recipeID, recipeID))
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("The app is not shown working: %s. Drive each with `bts prove run %s --journey <name> --cmd \"<drive>\" --evidence <path>`, "+
		"or, when it cannot run here, `bts prove defer %s --journey <name> --reason \"...\" --owner \"...\"`.",
		strings.Join(parts, "; "), recipeID, recipeID)
}

// passedButForMovedCode reports whether the journey's last drive would
// have passed had the code held still while it ran.
func passedButForMovedCode(j *state.Journey) bool {
	run := *j.Run
	run.CodeHashAtStart = ""
	still := *j
	still.Run = &run
	return still.Passed()
}
