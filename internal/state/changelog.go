package state

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/pkg/version"
)

// ChangelogEntry records one action in the recipe evolution.
type ChangelogEntry struct {
	Timestamp    string   `json:"time"`
	Action       string   `json:"action"`                 // research, draft, improve, verify, debate, simulate, audit, assess, sync-check, finalize, implement, test, sync, status, adjudicate, review
	Input        string   `json:"input,omitempty"`        // what was acted on
	Output       string   `json:"output,omitempty"`       // what was produced
	BasedOn      []string `json:"based_on,omitempty"`     // dependencies
	Incorporates []string `json:"incorporates,omitempty"` // debates/sims incorporated
	Resolves     []string `json:"resolves,omitempty"`     // gaps resolved
	Result       string   `json:"result,omitempty"`       // summary (e.g., "0 critical, 2 major")
	Level        float64  `json:"level,omitempty"`        // level after this action
	// ImplHash is ImplHash over the task files when the action ran. Set
	// on test and review entries, so a review can be matched to the code
	// it judged and the tests that ran on it.
	ImplHash string `json:"impl_hash,omitempty"`
	// Via is where a phase change came from (PhaseViaGate, PhaseViaCLI);
	// empty on other actions and on entries written before it existed.
	Via string `json:"via,omitempty"`
	// BtsVersion is the bts build that wrote the entry
	// (version.GetTemplateVersion), stamped by AppendChangelog. r-003
	// started on one build and finished on another because a session start
	// updated the templates mid-recipe, and nothing in its record said which
	// build ran which phase (trial problem #55). Absent on entries written
	// before the field existed.
	BtsVersion string `json:"bts_version,omitempty"`
	// Passed is what the Stop hook recorded when this phase change passed
	// a completion marker: the marker and the overrides that carried the
	// recipe past its gates.  Absent on other entries, on a phase set by
	// hand, and on entries written before it existed.
	Passed *MarkerRecord `json:"passed,omitempty"`
}

// MarkerRecord is what the Stop hook records when a recipe passes a
// completion marker.  Overrides is empty, not absent, when no override
// was applied, so a reader tells "none applied" from an entry written
// before the record existed.  The reports read it in place of asking
// whether an override still matches the text: one that carried the
// recipe past its gate stays on the record after the document or code
// changes, or the override is revoked (issue #174).
type MarkerRecord struct {
	Marker    string        `json:"marker"`
	Overrides []OverrideRef `json:"overrides"`
}

// OverrideRef names the ledger record of an override the hook applied:
// its gate, its document and the revision it was pinned to.
type OverrideRef struct {
	Gate    string `json:"gate"`
	Doc     string `json:"doc,omitempty"`
	DocHash string `json:"doc_hash,omitempty"`
}

// ChangelogPath returns the changelog file path for a recipe.
func ChangelogPath(root, recipeID string) string {
	return filepath.Join(RecipeDir(root, recipeID), "changelog.jsonl")
}

// AppendChangelog adds an entry to the recipe's changelog, stamped with
// the time and the bts build that wrote it.
func AppendChangelog(root, recipeID string, entry *ChangelogEntry) error {
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if entry.BtsVersion == "" {
		entry.BtsVersion = version.GetTemplateVersion()
	}
	return AppendJSONL(ChangelogPath(root, recipeID), entry)
}

// LogPhaseChange records a phase change in the changelog as action
// "phase", with the bts build that made it. Every place that moves a
// recipe's phase calls it beside its phase_change metric: the metric lives
// in .bts/local and is not committed, so without this entry the recipe's
// own history could not say which build ran which phase (trial problem
// #55). from is "" for a recipe's first phase.
func LogPhaseChange(root, recipeID, from, to string) error {
	return LogPhaseChangeVia(root, recipeID, from, to, "")
}

// Phase-change sources LogPhaseChangeVia records.  A completion through the
// Stop hook's gates is PhaseViaGate; a phase set on the command line
// (`bts recipe log --phase`, `bts recipe cancel`) is PhaseViaCLI, which for
// complete or finalize means --force.  The feature store reads it to tell a
// gated completion from a forced one.
const (
	PhaseViaGate = "gate"
	PhaseViaCLI  = "cli"
)

// LogPhaseChangeVia is LogPhaseChange with the source of the change, kept on
// the changelog entry.
func LogPhaseChangeVia(root, recipeID, from, to, via string) error {
	return logPhaseChange(root, recipeID, from, to, via, nil)
}

// LogMarkerPassed is LogPhaseChangeVia for a completion through the Stop
// hook's gates (PhaseViaGate), with what the hook recorded at the marker.
func LogMarkerPassed(root, recipeID, from, to string, rec *MarkerRecord) error {
	if rec != nil && rec.Overrides == nil {
		rec.Overrides = []OverrideRef{}
	}
	return logPhaseChange(root, recipeID, from, to, PhaseViaGate, rec)
}

func logPhaseChange(root, recipeID, from, to, via string, passed *MarkerRecord) error {
	// A move to the phase the recipe is already in is no transition: it
	// wrote "discovery → discovery" rows that `bts stats` printed as extra
	// 0 s stages (trial problem #94).
	if from == to {
		return nil
	}
	shown := from
	if shown == "" {
		shown = "(new)"
	}
	err := AppendChangelog(root, recipeID, &ChangelogEntry{
		Action: "phase",
		Result: shown + " → " + to,
		Via:    via,
		Passed: passed,
	})
	// Observers run after the entry is written, so they can read it.
	for _, o := range phaseObservers {
		o(root, recipeID, from, to)
	}
	return err
}

// AddPhaseObserver registers f to be told of every phase change
// LogPhaseChange records, which is every phase change: `bts recipe create`,
// `bts recipe log --phase`, `bts recipe cancel`, reconcile and the Stop
// hook's finalize and complete all go through it.  Observers run in the
// order added; from is "" for a new recipe.  An observer must not fail or
// block for long: the Stop hook has 10 s in all.
func AddPhaseObserver(f func(root, recipeID, from, to string)) {
	phaseObservers = append(phaseObservers, f)
}

var phaseObservers []func(root, recipeID, from, to string)

// ReadChangelog returns all parseable changelog entries in file order.
// Malformed lines are skipped — the changelog is append-only and one
// corrupt line must not invalidate the history. Used by the stop hook's
// simulate / sync-check-ordering gates.
func ReadChangelog(root, recipeID string) ([]ChangelogEntry, error) {
	f, err := os.Open(ChangelogPath(root, recipeID))
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var entries []ChangelogEntry
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var e ChangelogEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		entries = append(entries, e)
	}
	return entries, scanner.Err()
}
