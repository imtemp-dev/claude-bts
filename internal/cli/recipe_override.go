package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

func init() {
	recipeCmd.AddCommand(recipeOverrideCmd)
	recipeOverrideCmd.AddCommand(
		recipeOverrideGrantCmd, recipeOverrideListCmd, recipeOverrideRevokeCmd,
	)

	// pflag shows the first back-quoted word as the value's name (#126).
	recipeOverrideGrantCmd.Flags().String("gate", "", "The `gate` to bypass (bts recipe override list --gates lists them)")
	recipeOverrideGrantCmd.Flags().String("reason", "", "Why proceeding past this gate is the right call")
	recipeOverrideGrantCmd.Flags().String("doc", "", "Document the override applies to — also pins the revision it was granted on")
	recipeOverrideGrantCmd.Flags().StringArray("finding", nil, "Finding ID this override excuses (repeatable). Required unless --no-findings.")
	recipeOverrideGrantCmd.Flags().Bool("no-findings", false, "This gate is not about findings (e.g. a missing full pass)")
	_ = recipeOverrideGrantCmd.MarkFlagRequired("gate")
	_ = recipeOverrideGrantCmd.MarkFlagRequired("reason")

	recipeOverrideListCmd.Flags().Bool("json", false, "Emit JSON")
	recipeOverrideListCmd.Flags().Bool("all", false, "Include every record: stale, revoked, superseded and the rest")
	recipeOverrideListCmd.Flags().Bool("gates", false, "List the gate IDs an override can name")

	recipeOverrideRevokeCmd.Flags().String("gate", "", "Gate whose override is being taken back")
	recipeOverrideRevokeCmd.Flags().String("doc", "", "Document the revoked override applied to")
	recipeOverrideRevokeCmd.Flags().String("reason", "", "Why it no longer applies")
	_ = recipeOverrideRevokeCmd.MarkFlagRequired("gate")
	_ = recipeOverrideRevokeCmd.MarkFlagRequired("reason")
}

var recipeOverrideCmd = &cobra.Command{
	Use:   "override",
	Short: "Record a deliberate decision to proceed past a hard gate",
	Long: `A hard gate the operator disagrees with does not stop them — it stops the
recorded path and leaves the unrecorded one open. A measured recipe finalized
with seven majors open and a verify round marked failed: the completion gate
refused DONE, final.md got written from draft.md anyway, and the two real
decisions behind that lived only as prose in changelog.jsonl. status, doctor
and stats all went on reporting an ordinary finalized recipe.

This makes that bypass explicit and narrow:

  bts recipe override grant <id> --gate replicated_clean_pass \
      --doc draft.md --finding F-1a2b3c4d --finding F-5e6f7a8b \
      --reason "both majors are false claims in justification prose; neither
                changes a line of code or a test assertion"

An override names ONE gate, enumerates the findings it excuses, and pins a
revision: it applies only while the gate judges that revision, since the
judgement was about that text.  Once the gate judges another (a verify round
on edited text, or an edit to the spec falsifier_assigned reads), the
override is stale and the gate is enforced again.  It is refused for a gate
the recipe will not reach: one no completion marker of its type checks, one
whose markers the recipe is already past, or any gate of a cancelled recipe.
It lives in tracked state and shows up in status, doctor and stats while it
is in force.
Once a completion gate passes under it, the stop hook records that on the
phase change, and the recipe's history keeps it whatever is edited or
revoked after.

The implement gates (falsifiers_green, falsifiers_able_to_fail,
interrogate_clean, app_proven, review_before_done, sync_after_test) are
about the code, for a user who decides to finish without that step: their
override takes no --doc, is pinned to the code as it is now, and goes
stale when the code changes.  interrogate_clean and app_proven also gate
FIX DONE, where their override works the same way.  A fix recipe writes no
tasks.json, so its override is pinned to the files git lists in the
project, outside .bts/, .claude/ and .verify/: it needs a git repository,
and an edit to any of those files makes it stale.

  bts recipe override grant <id> --gate interrogate_clean --no-findings \
      --reason "the user decided to finish without the interrogate round"`,
}

var recipeOverrideGrantCmd = &cobra.Command{
	Use:   "grant [recipe-id]",
	Short: "Record an override of one hard gate",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// The arguments parsed; a refusal from here on is about the
		// recipe, and the usage text would bury it.
		cmd.SilenceUsage = true
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}
		recipeID, err := resolveRecipeID(args, root)
		if err != nil {
			return err
		}
		gate, _ := cmd.Flags().GetString("gate")
		reason, _ := cmd.Flags().GetString("reason")
		doc, _ := cmd.Flags().GetString("doc")
		findings, _ := cmd.Flags().GetStringArray("finding")
		noFindings, _ := cmd.Flags().GetBool("no-findings")

		if !engine.IsOverridableGate(gate) {
			return fmt.Errorf("unknown gate %q — run `bts recipe override list --gates` for the IDs that can be overridden", gate)
		}
		recipe, err := state.LoadRecipeState(root, recipeID)
		if err != nil {
			return fmt.Errorf("read recipe %s: %w", recipeID, err)
		}
		if err := overrideWouldBeRead(recipe, gate); err != nil {
			return err
		}
		if len(findings) == 0 && !noFindings {
			return fmt.Errorf("name the findings this override excuses with --finding, or pass --no-findings if the gate is not about findings.\n" +
				"An override without an enumerated set is a blanket pass, which is the thing this command exists to prevent")
		}
		// An implement gate is about the code, so its override is pinned to
		// the code's fingerprint and goes stale when the code changes
		// (trial problem #125).
		var codeHash string
		if engine.GatePinsCode(gate) {
			if doc != "" {
				return fmt.Errorf("%s is about the code, not a document: drop --doc.  The override is pinned to the code as it is now, "+
					"and a change to the code makes it stale", gate)
			}
			h, herr := state.RecipeImplHash(root, recipeID)
			if herr != nil || h == "" {
				return fmt.Errorf("could not fingerprint the recipe's code to pin this override (%v); "+
					"an override that is not pinned keeps applying after the code changes", herr)
			}
			codeHash = h
		}
		if engine.GateIsDocumentScoped(gate) && doc == "" {
			return fmt.Errorf("--doc is required for %s: it is a judgement about one document's text.\n"+
				"Without it the record matches every document at every revision and never goes stale, "+
				"which is a permanent project-wide bypass", gate)
		}

		rec := &state.OverrideRecord{
			Gate:     gate,
			Reason:   reason,
			Findings: findings,
		}
		if codeHash != "" {
			rec.Doc, rec.DocHash = state.CodeDoc, codeHash
		}
		if doc != "" {
			rec.Doc = filepath.Base(doc)
			h, ok, herr := state.FileContentHash(resolveDocPath(root, recipeID, doc))
			switch {
			case herr != nil || !ok:
				// An unpinnable override is a blanket pass for that
				// document — it survives every later edit to the text the
				// operator actually weighed. Refuse rather than record one
				// behind a warning nobody reads.
				return fmt.Errorf("could not read %s to pin this override to a revision "+
					"(looked in %s).\nPass a --doc path that resolves from here or from the recipe directory; "+
					"an override that is not pinned keeps applying after the text it excused has changed",
					doc, resolveDocPath(root, recipeID, doc))
			default:
				rec.DocHash = h
			}
			if last, lerr := state.LastVerifyEntryForDoc(root, recipeID, rec.Doc); lerr == nil && last != nil {
				rec.Iteration = last.Iteration
			}
		}

		// Warn — do not refuse — when a named finding is not in the
		// ledger. A typo should be visible; a legitimately hand-named
		// item should not be blocked.
		if states, ferr := state.LoadFindings(root, recipeID, rec.Doc); ferr == nil {
			known := map[string]bool{}
			for _, st := range states {
				known[st.ID] = true
			}
			var unknown []string
			for _, f := range findings {
				if !known[f] {
					unknown = append(unknown, f)
				}
			}
			if len(unknown) > 0 {
				fmt.Fprintf(os.Stderr,
					"[bts] warning: %s not found in the findings ledger for %s — check the IDs with `bts recipe findings list %s --open`\n",
					strings.Join(unknown, ", "), rec.Doc, recipeID)
			}
		}

		if err := state.AppendOverride(root, recipeID, rec); err != nil {
			return fmt.Errorf("record override: %w", err)
		}
		fmt.Printf("Override recorded: %s", gate)
		if rec.Doc != "" {
			fmt.Printf(" on %s", rec.Doc)
		}
		if len(findings) > 0 {
			fmt.Printf(" excusing %d finding(s)", len(findings))
		}
		fmt.Println()
		switch {
		case rec.Doc == state.CodeDoc:
			fmt.Println("  Pinned to the code as it is now. Changing the code makes it stale.")
		case rec.DocHash == "":
			fmt.Println("  NOT pinned to a revision — it will keep applying after the document changes.")
		default:
			fmt.Println("  Pinned to the current revision. Editing the document makes it stale.")
		}
		fmt.Printf("  This recipe now reports as overridden in `bts recipe status`, `bts doctor` and `bts stats`.\n")
		return nil
	},
}

var recipeOverrideListCmd = &cobra.Command{
	Use:   "list [recipe-id]",
	Short: "Show the overrides in force on a recipe, and those it passed a gate under",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if gates, _ := cmd.Flags().GetBool("gates"); gates {
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "GATE\tWHAT IT ENFORCES")
			for _, g := range engine.OverridableGates() {
				fmt.Fprintf(w, "%s\t%s\n", g.ID, state.TruncateRunes(g.Summary, 90))
			}
			return w.Flush()
		}

		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}
		recipeID, err := resolveRecipeID(args, root)
		if err != nil {
			return err
		}
		records, err := state.ReadOverrides(root, recipeID)
		if err != nil {
			return fmt.Errorf("read overrides: %w", err)
		}
		all, _ := cmd.Flags().GetBool("all")
		// Without --all the list is the overrides that count: the ones a
		// gate would apply now, and the ones a completion marker passed
		// under.  Every row says what its record means now, so under --all
		// a stale or revoked grant does not read as a live one.
		var states []string
		why := map[string]string{}
		if recipe, rerr := state.LoadRecipeState(root, recipeID); rerr != nil {
			// What a record means depends on the recipe's type and
			// phase.  Guessing them would misread a grant, so the ledger
			// is listed as it is.
			fmt.Fprintf(os.Stderr, "[bts] warning: recipe %s cannot be read (%v), so what each override means now is unknown; listing every record\n", recipeID, rerr)
			states = make([]string, len(records))
			for i := range states {
				states[i] = stateUnknown
			}
			all = true
		} else {
			view, verr := engine.RecipeOverrides(root, recipe)
			if verr != nil {
				return fmt.Errorf("read overrides: %w", verr)
			}
			states = recordStates(records, view)
			for _, s := range view.Stale {
				why[s.Gate+"\x00"+s.Doc] = s.Why
			}
		}
		var shown []overrideRow
		for i, r := range records {
			if all || counts(states[i]) {
				row := overrideRow{OverrideRecord: r, State: states[i]}
				if row.State == stateStale {
					row.Why = why[r.Gate+"\x00"+r.Doc]
				}
				shown = append(shown, row)
			}
		}
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(shown)
		}
		if len(shown) == 0 {
			fmt.Println("No gate overrides in force on this recipe, and none it passed a gate under.")
			if n := len(records); n > 0 && !all {
				fmt.Printf("  (%d record(s) in its ledger: `bts recipe override list %s --all` shows them and why each does not count)\n", n, recipeID)
			}
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		// Status and doctor never name a stale grant, so WHY is where the
		// reason it does not apply is read.
		fmt.Fprintln(w, "GATE\tDOC\tSTATE\tFINDINGS\tPINNED\tWHEN\tREASON\tWHY")
		for _, r := range shown {
			pinned := "no"
			if r.DocHash != "" {
				pinned = "yes"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n",
				r.Gate, r.Doc, r.State, len(r.Findings), pinned, r.Timestamp,
				state.TruncateRunes(strings.ReplaceAll(r.Reason, "\n", " "), 70), r.Why)
		}
		return w.Flush()
	},
}

var recipeOverrideRevokeCmd = &cobra.Command{
	Use:   "revoke [recipe-id]",
	Short: "Take back an override",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cwd, _ := os.Getwd()
		root, err := state.FindRoot(cwd)
		if err != nil {
			return fmt.Errorf("not a bts project: %w", err)
		}
		recipeID, err := resolveRecipeID(args, root)
		if err != nil {
			return err
		}
		gate, _ := cmd.Flags().GetString("gate")
		reason, _ := cmd.Flags().GetString("reason")
		doc, _ := cmd.Flags().GetString("doc")

		rec := &state.OverrideRecord{Gate: gate, Reason: reason, Revoked: true}
		if doc != "" {
			rec.Doc = filepath.Base(doc)
		}

		// Say what was actually taken back. Revoking nothing is not an
		// error — an operator tidying up should not be blocked — but it
		// must not read as having restored a gate.
		records, _ := state.ReadOverrides(root, recipeID)
		var standing []state.OverrideRecord
		for _, i := range state.StandingOverrides(records) {
			standing = append(standing, records[i])
		}

		// grant validates the gate name; revoke did not, and reported
		// success either way. A typo therefore filed a revocation that
		// matched no grant while telling the operator the gate was
		// enforced again — the one message they must be able to trust.
		// A gate no override can pass is still revocable when the ledger
		// holds a grant of it (written by hand), so the record doctor
		// reports can be cleared.
		if !engine.IsOverridableGate(gate) && !slices.ContainsFunc(standing, func(r state.OverrideRecord) bool { return r.Gate == gate }) {
			return fmt.Errorf("unknown gate %q — run `bts recipe override list --gates` for the IDs that can be overridden", gate)
		}

		// What the grants mean is read before and after the revocation, so
		// the message says what it changed: revoke said "The gate is
		// enforced again." for a grant already stale, and on a recipe past
		// the gate or complete (issue #181).
		recipe, lerr := state.LoadRecipeState(root, recipeID)
		var before *engine.OverrideView
		if lerr == nil {
			if v, verr := engine.RecipeOverrides(root, recipe); verr == nil {
				before = &v
			}
		}
		if err := state.AppendOverride(root, recipeID, rec); err != nil {
			return fmt.Errorf("record revocation: %w", err)
		}
		after, _ := state.ReadOverrides(root, recipeID)
		var taken []int
		still := map[int]bool{}
		for _, i := range state.StandingOverrides(after) {
			still[i] = true
		}
		for _, i := range state.StandingOverrides(records) {
			if !still[i] {
				taken = append(taken, i)
			}
		}
		fmt.Println(revokeMessage(root, recipe, gate, rec.Doc, records, taken, before))
		return nil
	},
}

// revokeMessage says what a revocation of gate (on doc) changed: the
// grants it took back (taken, positions in records, the ledger before
// it) and what they meant then (before, nil when it could not be read).
// Only a gate that applied a grant before and applies none now is
// enforced again; that is read from the view after the revocation, since
// the stop hook's fold, not the ledger's standing grants, decides it.
func revokeMessage(root string, recipe *state.RecipeState, gate, doc string, records []state.OverrideRecord, taken []int, before *engine.OverrideView) string {
	head := fmt.Sprintf("Override revoked: %s%s (%d record(s)).", gate, docSuffix(doc), len(taken))
	if before == nil {
		if len(taken) == 0 {
			return fmt.Sprintf("Revocation recorded for %s, but no override of that gate stood%s — nothing changed.", gate, docSuffix(doc))
		}
		return head + " The recipe cannot be read, so whether a gate applied it is not known."
	}
	if after, err := engine.RecipeOverrides(root, recipe); err == nil {
		now := map[string]bool{}
		for _, r := range after.InForce {
			now[r.Gate+"\x00"+r.Doc] = true
		}
		for _, r := range before.InForce {
			if r.Gate == gate && !now[r.Gate+"\x00"+r.Doc] {
				if len(taken) == 0 {
					return fmt.Sprintf("Revocation recorded for %s%s. The gate is enforced again.", gate, docSuffix(doc))
				}
				return head + " The gate is enforced again."
			}
		}
	}
	if len(taken) == 0 {
		return fmt.Sprintf("Revocation recorded for %s, but no override of that gate stood%s — nothing changed.", gate, docSuffix(doc))
	}
	states := recordStates(records, *before)
	find := func(match func(st string) bool) (int, bool) {
		for _, i := range taken {
			if match(states[i]) {
				return i, true
			}
		}
		return -1, false
	}
	if i, ok := find(func(st string) bool { return strings.HasPrefix(st, statePassed) || strings.HasPrefix(st, "before ") }); ok {
		for _, p := range before.Passed {
			if p.Index == i {
				return head + " The recipe's record keeps it (" + p.How() + "), and no gate reads it again: nothing changes."
			}
		}
	}
	if i, ok := find(func(st string) bool { return st == stateStale }); ok {
		for _, s := range before.Stale {
			if s.Gate == records[i].Gate && s.Doc == records[i].Doc {
				return head + " It did not apply — " + s.Why + " — so the gate was already enforced: nothing changes."
			}
		}
	}
	if _, ok := find(func(st string) bool { return st == stateNotChecked }); ok {
		return head + " No completion gate of this recipe read it, so no gate changes."
	}
	if _, ok := find(func(st string) bool { return st == stateCancelled }); ok {
		return head + " The recipe is cancelled, so no gate reads it again: nothing changes."
	}
	if _, ok := find(func(st string) bool { return st == stateInForce }); ok {
		// Only when the view after the revocation could not be read.
		return head + " The gate is enforced again."
	}
	return head + " The recipe is past every completion marker that checks it, so no gate reads it again: nothing changes."
}

// overrideWouldBeRead refuses an override the recipe's completion gates
// will not read: on a cancelled recipe, of a gate no completion marker of
// the recipe's type checks, or of a gate whose markers the recipe is
// already past.  grant accepted all three, and status, doctor and stats
// then reported the recipe as overridden while nothing had changed (issue
// #176).
func overrideWouldBeRead(r *state.RecipeState, gate string) error {
	if r.Phase == "cancelled" {
		return fmt.Errorf("recipe %s is cancelled: it reaches no completion marker again, so an override of %s would change nothing", r.ID, gate)
	}
	if why := engine.GateUncheckedWhy(gate, r.Type); why != "" {
		applies := strings.Join(engine.OverridableGatesFor(r.Type), ", ")
		if applies == "" {
			applies = "none"
		}
		return fmt.Errorf("%s is not checked for this recipe: %s.  An override of it would change nothing, "+
			"yet status, doctor and stats would report the recipe as overridden.\n"+
			"The overridable gates checked for %s: %s", gate, why, engine.RecipeKind(r.Type), applies)
	}
	if engine.GatePassed(gate, r) {
		var labels []string
		for _, m := range engine.GateMarkersFor(gate, r.Type) {
			labels = append(labels, engine.MarkerLabel(m))
		}
		return fmt.Errorf("recipe %s is in phase %s, past every completion marker that checks %s (%s): "+
			"its lifecycle does not reach them again, so an override would change nothing",
			r.ID, r.Phase, gate, strings.Join(labels, ", "))
	}
	return nil
}

// passedSummary names each override a completion marker passed under, for
// `bts recipe status`, or "" when none did.
func passedSummary(passed []engine.PassedOverride) string {
	parts := make([]string, 0, len(passed))
	for _, p := range passed {
		s := p.Gate
		if p.Doc != "" && p.Doc != state.CodeDoc {
			s += " on " + p.Doc
		}
		s += " at " + strings.TrimSuffix(p.Marker, " build")
		switch {
		case p.Forced:
			s += " (moved past without its gate)"
		case !p.Recorded:
			s += " (not recorded whether applied)"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

// What a ledger record means now, as `override list` names it.
const (
	stateInForce    = "in force"
	stateStale      = "stale"
	stateNotChecked = "not checked"
	stateCancelled  = "cancelled"
	stateSuperseded = "superseded"
	stateRevoked    = "revoked"
	stateRevocation = "revocation"
	stateNotApplied = "not applied"
	stateUnknown    = "unknown"
	statePassed     = "passed "
)

// overrideRow is one ledger record with what it means now.
type overrideRow struct {
	state.OverrideRecord
	State string `json:"state"`
	// Why says why a stale grant would not apply (engine.StaleOverride).
	Why string `json:"why,omitempty"`
}

// recordStates names what each ledger record means now, by its position
// in the ledger: a grant a later grant of the same gate and document
// replaced is superseded, one a later revocation took back is revoked,
// and a standing grant is in force, stale, not checked or cancelled as
// the view sorts it, or not applied at the markers the recipe is past.
// A grant a marker passed under says so, whatever came after it.
// Records are told apart by position, not content: two grants can match
// to the second.
func recordStates(records []state.OverrideRecord, v engine.OverrideView) []string {
	key := func(r state.OverrideRecord) string { return r.Gate + "\x00" + r.Doc }
	out := make([]string, len(records))
	standing := map[string]int{}
	for i, r := range records {
		if r.Revoked {
			out[i] = stateRevocation
			for k, j := range standing {
				if g := records[j]; g.Gate == r.Gate && (r.Doc == "" || r.Doc == g.Doc) {
					out[j] = stateRevoked
					delete(standing, k)
				}
			}
			continue
		}
		if j, ok := standing[key(r)]; ok {
			out[j] = stateSuperseded
		}
		standing[key(r)] = i
	}
	sorted := map[string]string{}
	for _, r := range v.InForce {
		sorted[key(r)] = stateInForce
	}
	for _, r := range v.Stale {
		sorted[key(r.OverrideRecord)] = stateStale
	}
	for _, r := range v.Inapplicable {
		sorted[key(r)] = stateNotChecked
	}
	for _, r := range v.Cancelled {
		sorted[key(r)] = stateCancelled
	}
	for k, i := range standing {
		st, ok := sorted[k]
		if !ok {
			// The recipe is past every marker that checks the gate, and
			// none passed under this grant.
			st = stateNotApplied
		}
		out[i] = st
	}
	// A grant a marker passed under is history, whatever came after it.
	for _, p := range v.Passed {
		if p.Index >= 0 && p.Index < len(out) {
			out[p.Index] = passedState(p)
		}
	}
	return out
}

// passedState names a grant on the record of a marker the recipe passed.
func passedState(p engine.PassedOverride) string {
	marker := strings.TrimSuffix(p.Marker, " build")
	switch {
	case p.Recorded:
		return statePassed + marker
	case p.Forced:
		return "before " + marker + ", no gate ran"
	}
	return "before " + marker + ", unrecorded"
}

// counts reports whether a record with this state is one `override list`
// shows without --all: in force, or on the record of a marker passed.
func counts(st string) bool {
	return st == stateInForce || strings.HasPrefix(st, statePassed) || strings.HasPrefix(st, "before ")
}

// docSuffix names the document a revocation applies to, for its message.
func docSuffix(doc string) string {
	if doc == "" {
		return ""
	}
	return " on " + doc
}

// resolveDocPath turns a --doc value into something readable from the
// project root, accepting both a bare basename and a full path.
func resolveDocPath(root, recipeID, doc string) string {
	if filepath.IsAbs(doc) {
		return doc
	}
	if strings.Contains(doc, string(filepath.Separator)) {
		return filepath.Join(root, doc)
	}
	return filepath.Join(state.RecipeDir(root, recipeID), doc)
}
