package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/review"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

var featureCmd = &cobra.Command{
	Use:   "feature",
	Short: "Plan a feature as several items, each worked as a recipe in its own worktree",
	Long: `A feature sits between the project and its recipes.  It lives in a store outside every
worktree ($BTS_FEATURE_STORE, else ~/.bts/features), found by id from anywhere.

The manager writes the plan and the decisions (create, item, confirm, close);
a child takes an item with "bts recipe create --feature <f> --item <i>" and its
recipe is synced into the store on every phase change.  Item progress is derived
from what the children wrote.`,
	GroupID: "recipe",
}

func init() {
	rootCmd.AddCommand(featureCmd)

	featureCreateCmd.Flags().String("title", "", "What the feature delivers")
	featureCreateCmd.Flags().String("slug", "", "The id's slug, f-NNN-<slug> (default: from the title); lowercase words joined by dashes")
	featureCreateCmd.Flags().String("ticket", "", "A ticket id (e.g. CU-…); a second create with the same ticket returns the open feature")
	featureCreateCmd.Flags().String("repo", "", "The repository's remote URL, when not run inside it")
	featureCreateCmd.Flags().String("base", "", "Base branch (default: origin/HEAD, else main)")
	featureCreateCmd.Flags().String("setup", "", "Command that makes a fresh checkout runnable (a dependency install); every item's copies run it")
	featureCreateCmd.Flags().String("delivery", "", "per-item (default: one draft pull request per item) or single-pr (one for the whole feature); see bts feature delivery")
	featureDeliveryCmd.Flags().String("answer", "", "The user's words; needed once the plan is confirmed")
	featureListCmd.Flags().Bool("json", false, "JSON output")
	featureStatusCmd.Flags().Bool("json", false, "JSON output (derived states, for review pages)")
	featureStatusCmd.Flags().Bool("orca", false, "With --json: also read the feature's Orca run live as orca_live (this session's hold on it, coordinator mail, workers; 10 s at most); the text output always does")
	featureNextCmd.Flags().Bool("json", false, "JSON output")
	featureConfirmCmd.Flags().String("answer", "", "The user's words confirming the intent, contracts and plan")
	featureConfirmCmd.Flags().String("via", "", "review: the user confirmed on the feature's review page; needs --hash")
	featureConfirmCmd.Flags().String("hash", "", "With --via review: the fingerprint on the confirm row the user pressed")
	featureCloseCmd.Flags().String("answer", "", "The user's words")
	featureCancelCmd.Flags().String("answer", "", "The user's words")
	featureContextCmd.Flags().String("recipe", "", "Also write the context into this recipe's directory (default: the active recipe bound to the item)")

	for _, c := range []*cobra.Command{featureItemAddCmd, featureItemEditCmd} {
		c.Flags().String("title", "", "Item title (becomes the recipe topic)")
		c.Flags().String("type", "", "Recipe type: "+strings.Join(feature.ItemTypes, ", "))
		c.Flags().Bool("express", false, "Express mode (build only)")
		c.Flags().StringSlice("depends-on", nil, "Items this one needs done first (comma-separated); <feature>/<item> names another feature's item, which must merge into the base branch first.  On edit the list replaces both kinds")
		c.Flags().String("notes", "", "The item's own plan, which its worker reads in bts feature context; a confirmation covers it.  On edit \"\" clears it")
		c.Flags().Int("issue", 0, "The GitHub issue the item's pull request closes: bts feature pr writes \"Closes #<n>\" when it opens the pull request.  It needs no new confirmation; on edit 0 clears it")
	}
	for _, c := range []*cobra.Command{featureItemSkipCmd, featureItemDeferCmd, featureItemReleaseCmd, featureItemRestoreCmd} {
		c.Flags().String("answer", "", "The user's words")
	}
	featureItemCmd.AddCommand(featureItemAddCmd, featureItemEditCmd, featureItemRemoveCmd, featureItemSkipCmd, featureItemDeferCmd, featureItemReleaseCmd, featureItemRestoreCmd)
	featureCmd.AddCommand(featureCreateCmd, featureListCmd, featureStatusCmd, featurePathCmd, featureItemCmd,
		featureConfirmCmd, featureNextCmd, featureContextCmd, featureHarvestCmd, featureReconcileCmd,
		featureCloseCmd, featureCancelCmd, featureSetupCmd, featureStackDepthCmd, featureMaxActiveCmd, featureRenameCmd, featureDeliveryCmd)
	featureRenameCmd.Flags().String("slug", "", "The new slug: lowercase words joined by dashes")
	featureSetupCmd.Flags().Bool("clear", false, "Remove the feature's setup")
	featureSetupCmd.Flags().String("teardown", "", "Command run in each of an item's mutation copies after the run, with the mutation undone, e.g. a reset of a database the worktrees share; \"\" clears it")
}

func printJSON(v interface{}) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

// cwdRoot is the bts project of the working directory, or "".
func cwdRoot() string {
	cwd, _ := os.Getwd()
	root, err := state.FindRoot(cwd)
	if err != nil {
		return ""
	}
	return root
}

// repoForCreate finds the repository a new feature belongs to.
func repoForCreate(flag string) (*feature.Repo, error) {
	if flag != "" {
		key := feature.RepoKey(flag)
		if key == "" {
			key = strings.ToLower(strings.Trim(flag, "/"))
		}
		if !feature.ValidKey(key) {
			return nil, fmt.Errorf("--repo %q is neither a remote URL nor a host/owner/name key", flag)
		}
		r := &feature.Repo{URL: flag, Key: key}
		// Run from a checkout of that repository, its git common dir lets
		// the ticket lookup find a feature made before it had an origin
		// (bts #137).
		if cwd, err := os.Getwd(); err == nil {
			if here, err := feature.RepoAt(cwd); err == nil && here.Key == key {
				r.CommonDir = here.CommonDir
			}
		}
		return r, nil
	}
	cwd, _ := os.Getwd()
	for _, d := range []string{cwdRoot(), cwd} {
		if d == "" {
			continue
		}
		if r, err := feature.RepoAt(d); err == nil {
			return r, nil
		}
	}
	return nil, fmt.Errorf("not inside a git repository: run in the repository or pass --repo <remote URL>")
}

var featureCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a draft feature and print its id",
	RunE: func(cmd *cobra.Command, args []string) error {
		title, _ := cmd.Flags().GetString("title")
		ticket, _ := cmd.Flags().GetString("ticket")
		repoFlag, _ := cmd.Flags().GetString("repo")
		base, _ := cmd.Flags().GetString("base")
		setup, _ := cmd.Flags().GetString("setup")
		slug, _ := cmd.Flags().GetString("slug")
		delivery, _ := cmd.Flags().GetString("delivery")
		repo, err := repoForCreate(repoFlag)
		if err != nil {
			return err
		}
		if base == "" {
			cwd, _ := os.Getwd()
			base = feature.DefaultBase(cwd)
		}
		dir, f, existed, err := feature.Create(feature.CreateOptions{Title: title, Slug: slug, Ticket: ticket, Repo: repo, Base: base, Setup: setup, Delivery: delivery})
		if err != nil {
			return err
		}
		if existed {
			fmt.Fprintf(os.Stderr, "[bts] ticket %s already has feature %s; returning it\n", ticket, f.ID)
		} else {
			fmt.Fprintf(os.Stderr, "[bts] feature %s in %s: write %s and %s there, add items, then confirm with the user\n", f.ID, dir, feature.IntentFile, feature.ContractsFile)
		}
		fmt.Println(f.ID)
		return nil
	},
}

var featureListCmd = &cobra.Command{
	Use:   "list",
	Short: "List features in the store",
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		dirs, err := feature.All()
		if err != nil {
			return err
		}
		var all []*feature.Status
		for _, d := range dirs {
			f, err := feature.Load(d)
			if err != nil {
				continue
			}
			s, err := feature.Derive(d, f)
			if err != nil {
				continue
			}
			all = append(all, s)
		}
		if asJSON {
			return printJSON(all)
		}
		if len(all) == 0 {
			fmt.Println("No features.")
			return nil
		}
		for _, s := range all {
			done := 0
			for _, it := range s.Items {
				if it.State == feature.StateDone || it.State == feature.StateSkipped {
					done++
				}
			}
			fmt.Printf("%-28s %-17s %d/%d items  %s  (%s)\n", s.ID, s.State, done, len(s.Items), s.Title, s.Repo.Key)
		}
		return nil
	},
}

// featureFromArgs resolves the feature named in args[0], or the one the
// working directory's recipe is bound to.
func featureFromArgs(args []string) (string, *feature.Feature, error) {
	id := ""
	if len(args) > 0 {
		id = args[0]
	} else if root := cwdRoot(); root != "" {
		if r, _ := state.GetActiveRecipe(root); r != nil && r.Feature != "" {
			id = r.Feature
		}
	}
	if id == "" {
		return "", nil, fmt.Errorf("name a feature (bts feature list shows them)")
	}
	dir, err := feature.Find(id)
	if err != nil {
		return "", nil, err
	}
	f, err := feature.Load(dir)
	return dir, f, err
}

var featureStatusCmd = &cobra.Command{
	Use:   "status [feature]",
	Short: "Show a feature's derived state: items, stages, attempts, and its Orca run",
	Long: `Shows a feature's derived state: its items, their stages and attempts.

For a feature on Orca it adds the run, read live and read-only (10 s at most):
whether this session holds the run (Orca wakes only the session that does;
bts feature attach binds it), the coordinator's unhandled mail, each item's
worker, and each worker that reported before its answer reached it.  With
--json that block is added as orca_live only when --orca asks for it.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		dir, f, err := featureFromArgs(args)
		if err != nil {
			return err
		}
		s, err := feature.Derive(dir, f)
		if err != nil {
			return err
		}
		if err := feature.MarkQueued(dir, f, s); err != nil {
			return err
		}
		cwd, _ := os.Getwd()
		if asJSON {
			if live, _ := cmd.Flags().GetBool("orca"); live {
				return printJSON(struct {
					*feature.Status
					OrcaLive *feature.OrcaRunView `json:"orca_live,omitempty"`
				}{s, feature.ReadOrcaRun(f, cwd)})
			}
			return printJSON(s)
		}
		fmt.Printf("%s: %s\n", s.ID, s.Title)
		fmt.Printf("  State: %s   Confirmation: %d   Base: %s   Repo: %s\n", s.State, s.Confirmation, s.BaseBranch, s.Repo.Key)
		if s.MaxStack != feature.DefaultMaxStack {
			fmt.Printf("  Stack depth: at most %d unmerged levels (default %d)\n", s.MaxStack, feature.DefaultMaxStack)
		}
		if s.MaxActive > 0 {
			held := "none"
			if len(s.InFlight) > 0 {
				held = strings.Join(s.InFlight, ", ")
			}
			fmt.Printf("  Max active: %d items in flight at once; in flight now: %s (as of the last dispatch)\n", s.MaxActive, held)
		} else if f.MaxActive > 0 && feature.OnMultica(f) {
			fmt.Printf("  Max active: %d, not applied: dispatch to Multica starts every ready item\n", f.MaxActive)
		}
		if len(s.Pending) > 0 {
			fmt.Printf("  Pending (not confirmed): %s\n", strings.Join(s.Pending, ", "))
		}
		for _, it := range s.Items {
			mark := " "
			if !it.InConfirmed {
				mark = "*"
			}
			line := fmt.Sprintf("  %s%-4s stage %d  %-10s %-9s %s", mark, it.ID, it.Stage, it.State, it.Type, it.Title)
			if len(it.DependsOn) > 0 {
				line += "  ← " + strings.Join(it.DependsOn, ",")
			}
			if it.Issue > 0 {
				line += fmt.Sprintf("  issue #%d", it.Issue)
			}
			fmt.Println(line)
			// The user confirms notes, so status shows them while there is
			// a plan to confirm (bts #136).
			if it.Notes != "" && (s.Confirmation == 0 || len(s.Pending) > 0) {
				for _, l := range strings.Split(it.Notes, "\n") {
					fmt.Println(strings.TrimRight("        notes: "+l, " "))
				}
			}
			for _, a := range it.After {
				if a.Met {
					fmt.Printf("        after %s: merged\n", a.Ref)
				} else {
					fmt.Printf("        after %s: waits: %s\n", a.Ref, a.Why)
				}
			}
			if l := it.Latest; l != nil {
				detail := fmt.Sprintf("        a%d %s", l.N, l.RecipeID)
				if l.Phase != "" {
					detail += " phase " + l.Phase
				}
				if l.Released {
					detail += " (released)"
				}
				if l.Worktree != "" {
					detail += "  in " + l.Worktree
				}
				fmt.Println(detail)
			}
			if p := it.PR; p != nil {
				fmt.Printf("        draft %s (%s → %s), opened by a%d\n", p.URL, p.Branch, p.Base, p.Attempt)
			}
			if it.Note != "" {
				fmt.Printf("        note: %s\n", it.Note)
			}
			if it.Waits != "" {
				fmt.Printf("        %s\n", it.Waits)
			}
		}
		if root := cwdRoot(); root != "" {
			recipes, _ := state.ListRecipes(root)
			for _, r := range recipes {
				if r.Feature != f.ID || !feature.Behind(root, r) {
					continue
				}
				// A harvest runs the sync a superseded attempt is refused
				// by, so it gets the refusal's own remedy (bts #218).
				if why := feature.Superseded(root, r.ID); why != "" {
					fmt.Printf("  This worktree's %s (%s) will not sync to the store: %s\n", r.ID, r.Phase, why)
					continue
				}
				fmt.Printf("  This worktree's %s (%s) is not synced to the store yet: bts feature harvest\n", r.ID, r.Phase)
			}
		}
		fmt.Println("  (* not in the latest confirmation)")
		// What the plan delivers, as the user confirms it (bts #40).
		if d := s.Delivery; d != nil {
			for _, l := range d.Lines {
				fmt.Println("  " + l)
			}
		}
		// A feature on Orca: this session's hold on its run, the run's mail
		// and workers, read live and read-only (#36).
		if v := feature.ReadOrcaRun(f, cwd); v != nil {
			for _, l := range v.StatusLines(f) {
				fmt.Println(l)
			}
		}
		return nil
	},
}

var featurePathCmd = &cobra.Command{
	Use:   "path <feature>",
	Short: "Print a feature's directory in the store",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		fmt.Println(dir)
		return nil
	},
}

var featureRenameCmd = &cobra.Command{
	Use:   "rename <feature> --slug <slug>",
	Short: "Give a draft feature a new slug: f-NNN-<slug>, same number",
	Long: `The feature's id, its directory in the store and its .ids entry change
together; f-NNN finds it as before.  Only a draft can be renamed: once it is
confirmed, closed, linked to Multica or Orca, or another feature's item waits
for it, its id is written where the store cannot change it.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		slug, _ := cmd.Flags().GetString("slug")
		if !cmd.Flags().Changed("slug") {
			return fmt.Errorf("pass --slug <slug>")
		}
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		newDir, f, err := feature.Rename(dir, slug)
		if err != nil {
			return err
		}
		if newDir != dir {
			fmt.Fprintf(os.Stderr, "[bts] feature renamed: %s\n", newDir)
		}
		fmt.Println(f.ID)
		return nil
	},
}

var featureSetupCmd = &cobra.Command{
	Use:   "setup <feature> [command]",
	Short: "Print or set the command that makes a fresh checkout of the feature's repository runnable",
	Long: `The setup is a dependency install, such as "cd agent_server && uv sync -q --extra dev".
An item's worktree starts from a fresh checkout, and bts runs the setup in every copy it makes
for that item (adversary copies, interrogate reruns, mutations, pins) unless the project's
implement.setup_cmd or a --setup flag says otherwise.  With no command it prints the setup,
and the teardown on a second line when there is one.

--teardown sets the command bts runs in each of an item's mutation copies after the run, with
the mutation undone, unless implement.teardown_cmd or bts falsifier mutate --teardown says
otherwise: a reset of a database the item worktrees share, which a falsifier that resets it
would otherwise leave built from a mutated migration.  --teardown "" clears it.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		clear, _ := cmd.Flags().GetBool("clear")
		teardown, _ := cmd.Flags().GetString("teardown")
		setTeardown := cmd.Flags().Changed("teardown")
		if len(args) == 1 && !clear && !setTeardown {
			f, err := feature.Load(dir)
			if err != nil {
				return err
			}
			fmt.Println(f.Setup)
			if f.Teardown != "" {
				fmt.Println("teardown: " + f.Teardown)
			}
			return nil
		}
		if len(args) == 2 || clear {
			setup := ""
			if len(args) == 2 {
				if clear {
					return fmt.Errorf("give a command or --clear, not both")
				}
				if setup = strings.TrimSpace(args[1]); setup == "" {
					return fmt.Errorf("the setup command is empty; use --clear to remove it")
				}
			}
			if err := feature.SetSetup(dir, setup); err != nil {
				return err
			}
		}
		if setTeardown {
			return feature.SetTeardown(dir, teardown)
		}
		return nil
	},
}

var featureMaxActiveCmd = &cobra.Command{
	Use:   "max-active <feature> [n]",
	Short: "Print or set how many of the feature's items Orca dispatch keeps in flight at once",
	Long: `On one machine every item's worker shares the same devices, databases, CPU and disk,
so a feature may cap how many are in flight at once (bts #147).  An item holds a slot while
its attempt is open, or while a worker dispatch started has not claimed it yet (for 30 minutes
at most); a done item waiting for its merge holds none.  Past the limit, dispatch --via orca
queues the ready items, by stage and then plan order, and a later dispatch starts them as
slots free.  0 removes the limit, the default.  The limit is a setting, not part of the plan:
changing it needs no confirmation, and the next dispatch uses it.  It bounds the work, not the
disk: worktrees stay until they are removed.  Dispatch to Multica does not apply it.  With no
n it prints the limit.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		if len(args) == 1 {
			f, err := feature.Load(dir)
			if err != nil {
				return err
			}
			fmt.Println(f.MaxActive)
			return nil
		}
		n, err := strconv.Atoi(strings.TrimSpace(args[1]))
		if err != nil || n < 0 {
			return fmt.Errorf("max active must be a whole number, 0 for no limit, not %q", args[1])
		}
		if err := feature.SetMaxActive(dir, n); err != nil {
			return err
		}
		f, err := feature.Load(dir)
		switch {
		case err != nil:
			return err
		case n == 0:
			fmt.Fprintf(os.Stderr, "[bts] %s: no limit on the items in flight\n", args[0])
		case feature.OnMultica(f):
			fmt.Fprintf(os.Stderr, "[bts] %s: max active %d recorded, but not applied: the feature runs on Multica, whose dispatch starts every ready item\n", args[0], n)
		default:
			fmt.Fprintf(os.Stderr, "[bts] %s: at most %d items in flight; dispatch queues the rest\n", args[0], n)
		}
		return nil
	},
}

var featureDeliveryCmd = &cobra.Command{
	Use:   "delivery <feature> [per-item|single-pr]",
	Short: "Print or set whether the feature delivers one draft pull request per item or one for the whole feature",
	Long: `per-item (the default): each item's recipe opens its own draft pull request, stacked on an
unmerged dependency's branch where the plan allows.  single-pr: the items are worked one
after another on one branch, and one draft pull request carries the whole feature; splitting
into items still orders the work and its review (bts #322).

The delivery is a setting, not part of the plan: changing it needs no new confirmation, but
once the plan is confirmed it needs the user's words (--answer), since the confirmation showed
the delivery shape.  It changes only while the feature is open and nothing is dispatched or
has a pull request.  Dispatch and bts feature pr do not run a single-pr feature yet: work its
items by hand on one branch.  With no mode it prints the mode.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		if len(args) == 1 {
			f, err := feature.Load(dir)
			if err != nil {
				return err
			}
			fmt.Println(f.DeliveryMode())
			return nil
		}
		answer, _ := cmd.Flags().GetString("answer")
		if err := feature.SetDelivery(dir, args[1], answer); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "[bts] %s delivers %s\n", args[0], strings.TrimSpace(args[1]))
		if f, err := feature.Load(dir); err == nil {
			if d := feature.Delivery(f); d != nil {
				fmt.Fprintln(os.Stderr, "[bts] the plan now delivers:")
				for _, l := range d.Lines {
					fmt.Fprintln(os.Stderr, "  "+l)
				}
			}
		}
		return nil
	},
}

var featureStackDepthCmd = &cobra.Command{
	Use:   "stack-depth <feature> [depth]",
	Short: "Print or set how many unmerged items deep the feature's stacked pull requests may go",
	Long: fmt.Sprintf(`An item whose one dependency has not merged starts on that dependency's draft pull
request branch, stacked.  Dispatch starts it only while the stack stays within this many
unmerged levels; past that it waits for a merge.  The default is %d, and setting %d returns
the feature to the default.  The depth is a setting, not part of the plan: changing it needs
no new confirmation, and the next dispatch uses it.  With no depth it prints the depth.`, feature.DefaultMaxStack, feature.DefaultMaxStack),
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		if len(args) == 1 {
			f, err := feature.Load(dir)
			if err != nil {
				return err
			}
			fmt.Println(f.StackLimit())
			return nil
		}
		n, err := strconv.Atoi(strings.TrimSpace(args[1]))
		if err != nil || n < 1 {
			return fmt.Errorf("the stack depth must be a whole number of at least 1, not %q", args[1])
		}
		if err := feature.SetMaxStack(dir, n); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "[bts] %s: stacks may go %d unmerged levels deep (default %d)\n", args[0], n, feature.DefaultMaxStack)
		// A confirmed plan's delivery shape changes without a new
		// confirmation: say what it is now (bts #40).
		if f, err := feature.Load(dir); err == nil && len(f.Confirmations) > 0 {
			if d := feature.Delivery(f); d != nil {
				fmt.Fprintln(os.Stderr, "[bts] the confirmed plan now delivers:")
				for _, l := range d.Lines {
					fmt.Fprintln(os.Stderr, "  "+l)
				}
			}
		}
		return nil
	},
}

var featureItemCmd = &cobra.Command{
	Use:   "item",
	Short: "Change a feature's plan (manager)",
}

func itemSpec(cmd *cobra.Command) feature.ItemSpec {
	var s feature.ItemSpec
	if cmd.Flags().Changed("title") {
		v, _ := cmd.Flags().GetString("title")
		s.Title = &v
	}
	if cmd.Flags().Changed("type") {
		v, _ := cmd.Flags().GetString("type")
		s.Type = &v
	}
	if cmd.Flags().Changed("express") {
		v, _ := cmd.Flags().GetBool("express")
		s.Express = &v
	}
	if cmd.Flags().Changed("depends-on") {
		v, _ := cmd.Flags().GetStringSlice("depends-on")
		s.DependsOn = &v
	}
	if cmd.Flags().Changed("notes") {
		v, _ := cmd.Flags().GetString("notes")
		s.Notes = &v
	}
	if cmd.Flags().Changed("issue") {
		v, _ := cmd.Flags().GetInt("issue")
		s.Issue = &v
	}
	return s
}

// issueOnOpenPRNote says, when the item already has a pull request, that
// its body is not rewritten for the issue changed from old to issue: a new
// one is added, and an old one taken out, by hand (bts #136).
func issueOnOpenPRNote(dir, item string, old, issue int) {
	f, err := feature.Load(dir)
	if err != nil {
		return
	}
	s, err := feature.Derive(dir, f)
	if err != nil {
		return
	}
	for _, it := range s.Items {
		if it.ID != item || it.PR == nil || it.PR.URL == "" || it.Merged {
			continue
		}
		var todo []string
		if issue > 0 {
			todo = append(todo, fmt.Sprintf("add \"Closes #%d\"", issue))
		}
		if old > 0 {
			todo = append(todo, fmt.Sprintf("take out its closing reference to #%d", old))
		}
		fmt.Fprintf(os.Stderr, "[bts] %s already has a pull request, %s, whose body bts writes only when it opens one: %s by hand (the next bts feature pr checks the new issue)\n", item, it.PR.URL, strings.Join(todo, " and "))
	}
}

func pendingNote(dir string) {
	if f, err := feature.Load(dir); err == nil && len(f.Confirmations) > 0 {
		if p := feature.Pending(dir, f); len(p) > 0 {
			fmt.Fprintf(os.Stderr, "[bts] the %s changed since confirmation %d; it takes effect when the user confirms again (bts feature confirm)\n", strings.Join(p, ", "), len(f.Confirmations))
		}
	}
}

var featureItemAddCmd = &cobra.Command{
	Use:   "add <feature>",
	Short: "Add an item and print its id",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		id, err := feature.AddItem(dir, itemSpec(cmd))
		if err != nil {
			return err
		}
		pendingNote(dir)
		fmt.Println(id)
		return nil
	},
}

var featureItemEditCmd = &cobra.Command{
	Use:   "edit <feature> <item>",
	Short: "Change an item's title, type, mode, dependencies, notes or issue",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		spec := itemSpec(cmd)
		old := 0
		if f, err := feature.Load(dir); err == nil {
			if it := f.Item(args[1]); it != nil {
				old = it.Issue
			}
		}
		if err := feature.EditItem(dir, args[1], spec); err != nil {
			return err
		}
		pendingNote(dir)
		if spec.Issue != nil && *spec.Issue != old {
			issueOnOpenPRNote(dir, args[1], old, *spec.Issue)
		}
		return nil
	},
}

var featureItemRemoveCmd = &cobra.Command{
	Use:   "remove <feature> <item>",
	Short: "Remove an item nobody has started and nothing depends on",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		if err := feature.RemoveItem(dir, args[1]); err != nil {
			return err
		}
		pendingNote(dir)
		return nil
	},
}

func decideCmd(kind, short string) *cobra.Command {
	return &cobra.Command{
		Use:   kind + " <feature> <item>",
		Short: short,
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := feature.Find(args[0])
			if err != nil {
				return err
			}
			answer, _ := cmd.Flags().GetString("answer")
			return feature.DecideItem(dir, args[1], kind, answer)
		},
	}
}

var featureItemSkipCmd = decideCmd("skip", "Record the user's decision that an item is not needed")
var featureItemDeferCmd = decideCmd("defer", "Record the user's decision to do an item later, outside this feature")

var featureItemRestoreCmd = &cobra.Command{
	Use:   "restore <feature> <item>",
	Short: "Undo a skip or defer (the user's decision)",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		answer, _ := cmd.Flags().GetString("answer")
		return feature.RestoreItem(dir, args[1], answer)
	},
}

var featureItemReleaseCmd = &cobra.Command{
	Use:   "release <feature> <item>",
	Short: "Free an item from a worker that will not finish it: its open attempt, or an Orca worker start that never claimed it",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		answer, _ := cmd.Flags().GetString("answer")
		r, err := feature.ReleaseWorker(dir, args[1], answer)
		if err != nil {
			return err
		}
		if r.Dispatch != "" {
			fmt.Printf("Released %s's start: worker %s never claimed it.  If it still runs, stop it: orca orchestration worker-stop --dispatch %s.  The next dispatch starts a new worker.\n", args[1], r.Dispatch, r.Dispatch)
			return nil
		}
		fmt.Printf("Released %s a%d.\n", args[1], r.Attempt)
		return nil
	},
}

var featureConfirmCmd = &cobra.Command{
	Use:   "confirm <feature>",
	Short: "Record the user's confirmation of the intent, contracts and plan, and pin them",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		answer, _ := cmd.Flags().GetString("answer")
		via, _ := cmd.Flags().GetString("via")
		hash, _ := cmd.Flags().GetString("hash")
		switch via {
		case "":
			if strings.TrimSpace(hash) != "" {
				return errors.New("--hash goes with --via review")
			}
		case "review":
			cmd.SilenceUsage = true
			if answer, err = featureReviewAnswer(args[0], hash, answer); err != nil {
				return err
			}
		default:
			return fmt.Errorf("--via takes review, got %q", via)
		}
		n, err := feature.Confirm(dir, answer)
		if err != nil {
			cmd.SilenceUsage = true
			return err
		}
		fmt.Printf("Confirmation %d recorded; %s/%s/%d holds what was confirmed.\n", n, dir, feature.ConfirmedDir, n)
		return nil
	},
}

// featureReviewAnswer checks a confirmation made on the feature's review
// page and returns the answer to record: the fingerprint must be the
// current one of the intent, contracts and plan together, and the page may
// hold no open notes or proposals.
func featureReviewAnswer(ref, hash, answer string) (string, error) {
	if strings.TrimSpace(answer) == "" {
		return "", errors.New("--answer is required: the user's words on the confirm row")
	}
	sub, err := featureSubject(ref)
	if err != nil {
		return "", err
	}
	if err := review.ConfirmCheck(sub, sub.Bundle, hash); err != nil {
		return "", err
	}
	s, err := review.Load(sub)
	if err != nil {
		return "", err
	}
	v := 0
	if d := s.Docs[sub.Bundle]; d != nil {
		v = d.Version
	}
	return fmt.Sprintf("Confirmed on the review page, feature v%d (%s): %s", v, strings.TrimSpace(hash), strings.TrimSpace(answer)), nil
}

var featureNextCmd = &cobra.Command{
	Use:   "next <feature>",
	Short: "List the confirmed items ready to start",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		f, err := feature.Load(dir)
		if err != nil {
			return err
		}
		ready, s, err := feature.Next(dir, f)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(ready)
		}
		if s.Confirmation == 0 {
			fmt.Printf("%s is not confirmed yet.\n", f.ID)
			return nil
		}
		if len(s.Pending) > 0 {
			fmt.Fprintf(os.Stderr, "[bts] the %s changed since confirmation %d; only the confirmed plan is offered\n", strings.Join(s.Pending, ", "), s.Confirmation)
		}
		// An item held only by another feature's items says what for (bts
		// #158).
		waits := feature.AfterWaits(dir, f, s)
		if len(ready) == 0 {
			fmt.Printf("Nothing ready (feature %s).\n", s.State)
		}
		for _, it := range ready {
			fmt.Printf("%s  stage %d  %s  %s\n    start it in a worktree: bts recipe create --feature %s --item %s\n", it.ID, it.Stage, it.Type, it.Title, f.ID, it.ID)
		}
		for _, it := range s.Items {
			if why := waits[it.ID]; why != "" {
				fmt.Printf("%s  waits: %s\n", it.ID, why)
			}
		}
		return nil
	},
}

var featureContextCmd = &cobra.Command{
	Use:   "context <feature> <item>",
	Short: "Print what a child needs for an item: the confirmed intent and contracts, and earlier items' results",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		root := cwdRoot()
		wt := root
		if wt == "" {
			wt, _ = os.Getwd()
		}
		doc, served, err := feature.Context(args[0], args[1], wt)
		if err != nil {
			return err
		}
		fmt.Print(doc)
		recipeID, _ := cmd.Flags().GetString("recipe")
		if recipeID == "" && root != "" {
			if r, _ := state.GetActiveRecipe(root); r != nil && r.FeatureItem == args[1] && feature.SameID(args[0], r.Feature) {
				recipeID = r.ID
			}
		}
		if recipeID != "" && root != "" {
			rdir := state.RecipeDir(root, recipeID)
			if err := os.WriteFile(filepath.Join(rdir, "feature-context.md"), []byte(doc), 0644); err != nil {
				return err
			}
			if err := state.WriteJSON(filepath.Join(rdir, "feature-context.json"), served); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "[bts] context written to %s (feature-context.md, feature-context.json)\n", rdir)
		}
		return nil
	},
}

var featureHarvestCmd = &cobra.Command{
	Use:   "harvest [recipe-id]",
	Short: "Sync this worktree's feature-bound recipes into the store now (it also happens on every phase change)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root := cwdRoot()
		if root == "" {
			return fmt.Errorf("not a bts project")
		}
		if len(args) == 1 {
			r, err := state.LoadRecipeState(root, args[0])
			if err != nil {
				return err
			}
			if r.Feature == "" {
				return fmt.Errorf("%s is bound to no feature; nothing to harvest", args[0])
			}
			if err := feature.Sync(root, args[0]); err != nil {
				return err
			}
			fmt.Printf("Synced %s.\n", args[0])
			return nil
		}
		synced, err := feature.SyncPending(root)
		for _, id := range synced {
			fmt.Printf("Synced %s.\n", id)
		}
		if err != nil {
			return err
		}
		if len(synced) == 0 {
			fmt.Println("Nothing behind.")
		}
		return nil
	},
}

var featureReconcileCmd = &cobra.Command{
	Use:   "reconcile <feature>",
	Short: "Show what changed in each item since the manager last looked, and move the cursor",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		changes, err := feature.Reconcile(dir)
		if err != nil {
			return err
		}
		if len(changes) == 0 {
			fmt.Println("No change since the last reconcile.")
		}
		for _, c := range changes {
			fmt.Printf("%s: %s\n", c.Item, c.Text)
		}
		return nil
	},
}

func closeCmd(kind, use, short string) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <feature>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := feature.Find(args[0])
			if err != nil {
				return err
			}
			answer, _ := cmd.Flags().GetString("answer")
			return feature.Close(dir, kind, answer)
		},
	}
}

var featureCloseCmd = closeCmd("done", "close", "Close a feature whose items are all done, skipped or deferred (the user's decision)")
var featureCancelCmd = closeCmd("cancelled", "cancel", "Cancel a feature (the user's decision)")
