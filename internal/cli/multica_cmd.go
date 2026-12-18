package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/multica"
	"github.com/imtemp-dev/claude-bts/internal/orca"
	"github.com/imtemp-dev/claude-bts/internal/state"
	"github.com/spf13/cobra"
)

var multicaCmd = &cobra.Command{
	Use:     "multica",
	Short:   "Connect bts features to a Multica workspace",
	GroupID: "tools",
}

var multicaSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Install the bts-feature-manager and bts-feature-worker skills in the Multica workspace, give them to the two agents, and record the agents for the feature store",
	RunE: func(cmd *cobra.Command, args []string) error {
		mName, _ := cmd.Flags().GetString("manager")
		wName, _ := cmd.Flags().GetString("worker")
		if mName == "" || wName == "" {
			return fmt.Errorf("name both agents: --manager <name|id> --worker <name|id>")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		manager, err := multica.ResolveAgent(ctx, mName)
		if err != nil {
			return err
		}
		worker, err := multica.ResolveAgent(ctx, wName)
		if err != nil {
			return err
		}
		ids := map[string]string{}
		for _, s := range multica.Skills {
			id, created, err := multica.UpsertSkill(ctx, s)
			if err != nil {
				return fmt.Errorf("skill %s: %w", s.Name, err)
			}
			ids[s.Name] = id
			verb := "updated"
			if created {
				verb = "created"
			}
			fmt.Printf("Skill %s %s (%s)\n", s.Name, verb, id)
		}
		if err := multica.AttachSkill(ctx, manager.ID, ids["bts-feature-manager"]); err != nil {
			return err
		}
		if err := multica.AttachSkill(ctx, worker.ID, ids["bts-feature-worker"]); err != nil {
			return err
		}
		cfg := &feature.MulticaConfig{Manager: manager.ID, Worker: worker.ID}
		if old, err := feature.LoadMulticaConfig(); err == nil {
			cfg.BranchPrefix = old.BranchPrefix
		}
		if cmd.Flags().Changed("branch-prefix") {
			cfg.BranchPrefix, _ = cmd.Flags().GetString("branch-prefix")
		}
		if err := feature.SaveMulticaConfig(cfg); err != nil {
			return err
		}
		if cfg.BranchPrefix != "" {
			fmt.Printf("Item branches: %s<ticket>-<issue key>-<slug>\n", cfg.BranchPrefix)
		}
		fmt.Printf("Manager %s and worker %s recorded for the feature store.\n", manager.Name, worker.Name)
		return nil
	},
}

var featurePublishCmd = &cobra.Command{
	Use:   "publish <feature>",
	Short: "Create the feature's parent issue on Multica, assigned to the manager agent, once the user said to start",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		manager, _ := cmd.Flags().GetString("manager")
		worker, _ := cmd.Flags().GetString("worker")
		if manager == "" || worker == "" {
			cfg, err := feature.LoadMulticaConfig()
			if err != nil {
				return err
			}
			if manager == "" {
				manager = cfg.Manager
			}
			if worker == "" {
				worker = cfg.Worker
			}
		}
		link, existed, err := feature.Publish(dir, manager, worker)
		if err != nil {
			return err
		}
		if existed {
			fmt.Printf("Already published as %s.\n", link.ParentKey)
		} else {
			fmt.Printf("Published as %s; the manager's run there dispatches the first items.\n", link.ParentKey)
		}
		return nil
	},
}

var featureDispatchCmd = &cobra.Command{
	Use:   "dispatch <feature>",
	Short: "Start the feature's ready items and keep its runs in step with the confirmed plan (Multica sub-issues, or Orca workers with --via orca)",
	Long: `Starts each ready item of a confirmed feature where it should start (the
feature's base branch, or stacked on one unmerged item's draft pull request),
records merged pull requests, asks a stacked item to restack once the item
under it merged, and says when every item is settled.

--via multica (the default for a feature published to Multica) keeps the
feature's Multica sub-issues in step; the manager agent runs it.

--via orca starts each ready item as an Orca orchestration worker in a child
worktree of this one, and must run from your Claude session in an Orca
terminal: Orca binds the workers to the session that started them and wakes
it when they ask or finish.  Before it starts or messages a worker of a
feature that has a run, it binds that run to this session if it holds none
(as bts feature attach does), and refuses a session that coordinates another
run.  A feature dispatched once to Orca stays there.
orca.launch decides: ask (the default) shows what would start and starts it
only with --yes, auto starts it, off refuses.`,
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		via, _ := cmd.Flags().GetString("via")
		if via == "" {
			via = "multica"
			if f, err := feature.Load(dir); err == nil && f.Orca != nil {
				via = "orca"
			}
		}
		var actions []feature.Action
		switch via {
		case "multica":
			actions, err = feature.Dispatch(dir)
		case "orca":
			actions, err = dispatchOrca(cmd, args[0], dir)
		default:
			return fmt.Errorf("--via takes multica or orca, got %q", via)
		}
		for _, a := range actions {
			switch {
			case a.Item != "" && a.Issue != "":
				fmt.Printf("%s %s: %s\n", a.Item, a.Issue, a.What)
			case a.Item != "":
				fmt.Printf("%s: %s\n", a.Item, a.What)
			case a.Issue != "":
				fmt.Printf("%s: %s\n", a.Issue, a.What)
			default:
				fmt.Printf("%s: %s\n", args[0], a.What)
			}
		}
		if err != nil {
			return err
		}
		if len(actions) == 0 {
			fmt.Println("In step; nothing to do.")
		}
		return nil
	},
}

// itemArgs resolves <feature> <item>, or the worktree's newest bound recipe.
func itemArgs(args []string) (root, fid, item string, err error) {
	root = cwdRoot()
	if root == "" {
		return "", "", "", fmt.Errorf("not a bts project: run this in the item's worktree")
	}
	if len(args) == 2 {
		return root, args[0], args[1], nil
	}
	recipes, err := state.ListRecipes(root)
	if err != nil {
		return "", "", "", err
	}
	// A recipe merged in from another worktree is not this worktree's item
	// (bts #316).
	var best *state.RecipeState
	for _, r := range recipes {
		if r.Feature != "" && !state.Arrived(root, r) && (best == nil || r.StartedAt > best.StartedAt) {
			best = r
		}
	}
	if best == nil {
		return "", "", "", fmt.Errorf("this worktree has no feature item's recipe; name it: <feature> <item>")
	}
	return root, best.Feature, best.FeatureItem, nil
}

var featurePRCmd = &cobra.Command{
	Use:   "pr [feature item]",
	Short: "Push the item's branch and open its draft pull request, or push to the one open (worker, after the recipe completes)",
	Long: `Renames a branch Multica named (agent/…) to <prefix><ticket>-<issue key>-<slug>, pushes it,
and opens a draft pull request against the item's base: the feature's base branch, or the
branch of the unmerged item it is stacked on.  Run again, it pushes new commits to the same
pull request.  A branch rebased since (on its base, after other items merged) replaces the
old one, leased on the head bts last pushed: it must hold a rebased copy of every commit bts
pushed, and commits on origin that bts did not push stop it.  It never marks a pull request ready, merges, or pushes another branch.

The title is the item's, after the feature's ticket in brackets when it has one.
--closes <n> starts the body with "Closes #<n>" (the item's tracking issue), after the
item's own issue (bts feature item edit --issue), and --body-append adds text at its end.
On a pull request already open, --closes and --body-append add to its body what it lacks
(the same text again changes nothing); the item's own issue is added only when bts opens it.

Uncommitted changes refuse, named, except bts's own files (.bts/, .claude/, .verify/ and what
a template update writes elsewhere).  --leave-uncommitted goes ahead with files the item's
commits did not touch (a lockfile a tool rewrote) left uncommitted in the worktree; they are
never pushed, and pr.json records them.`,
	Args: cobra.RangeArgs(0, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, fid, item, err := itemArgs(args)
		if err != nil {
			return err
		}
		closes, _ := cmd.Flags().GetIntSlice("closes")
		appendText, _ := cmd.Flags().GetString("body-append")
		leave, _ := cmd.Flags().GetBool("leave-uncommitted")
		followUp, _ := cmd.Flags().GetBool("follow-up")
		pr, created, err := feature.OpenDraftPRWith(root, fid, item, feature.PROptions{Closes: closes, BodyAppend: appendText, LeaveUncommitted: leave, FollowUp: followUp})
		if err != nil {
			cmd.SilenceUsage = true
			return err
		}
		verb := "Pushed to"
		if created {
			verb = "Opened draft"
		} else if pr.BodyEdited {
			fmt.Fprintf(os.Stderr, "[bts] %s was already open: its body now has what --closes and --body-append name\n", pr.URL)
		} else if len(closes) > 0 || strings.TrimSpace(appendText) != "" {
			fmt.Fprintf(os.Stderr, "[bts] %s was already open, and its body already has what --closes and --body-append name\n", pr.URL)
		}
		if !created {
			if n, err := feature.MissingIssue(root, fid, item, pr); err != nil {
				fmt.Fprintf(os.Stderr, "[bts] could not read %s's body to check it closes the item's issue #%d: %v\n", pr.URL, n, err)
			} else if n > 0 {
				fmt.Fprintf(os.Stderr, "[bts] %s's body does not close the item's issue #%d: add it with bts feature pr --closes %d\n", pr.URL, n, n)
			}
		}
		fmt.Fprintf(os.Stderr, "[bts] %s %s (%s → %s)\n", verb, pr.URL, pr.Branch, pr.ShownBase())
		if len(pr.LeftUncommitted) > 0 {
			fmt.Fprintf(os.Stderr, "[bts] left uncommitted, not in the pull request: %s\n", strings.Join(pr.LeftUncommitted, ", "))
		}
		fmt.Println(pr.URL)
		return nil
	},
}

var featureRestackCmd = &cobra.Command{
	Use:   "restack [feature item]",
	Short: "Move the item's branch onto the base branch after the item it was stacked on merged, and point its pull request there if it has one (worker)",
	Args:  cobra.RangeArgs(0, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, fid, item, err := itemArgs(args)
		if err != nil {
			return err
		}
		rs, err := feature.Restack(root, fid, item)
		if err != nil {
			cmd.SilenceUsage = true
			return err
		}
		if rs.Noop {
			fmt.Printf("Already on %s (the item's commits begin at %s); nothing to restack.\n", rs.ToRef, shortSHA(rs.NewFork))
			return nil
		}
		fmt.Printf("Restacked onto %s (fork %s → %s); head %s.\n", rs.ToRef, shortSHA(rs.OldFork), shortSHA(rs.NewFork), shortSHA(rs.HeadSHA))
		return nil
	},
}

func shortSHA(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return s
}

func init() {
	rootCmd.AddCommand(multicaCmd)
	multicaCmd.AddCommand(multicaSetupCmd)
	multicaSetupCmd.Flags().String("manager", "", "The manager agent (name or id)")
	multicaSetupCmd.Flags().String("worker", "", "The worker agent (name or id)")
	multicaSetupCmd.Flags().String("branch-prefix", "", "Prefix for item branches, e.g. Your-Name/ (kept from the last setup when not given)")
	featureCmd.AddCommand(featurePRCmd, featureRestackCmd)
	featurePRCmd.Flags().IntSlice("closes", nil, "GitHub issue the pull request closes, e.g. the item's tracking issue (repeatable); writes \"Closes #<n>\" at the top of the body")
	featurePRCmd.Flags().String("body-append", "", "Text added at the end of the pull request's body, when it is opened or, already open, when its body does not hold the text yet")
	featurePRCmd.Flags().Bool("leave-uncommitted", false, "Go ahead with uncommitted files the item's commits did not touch (a lockfile a tool rewrote) left out of the pull request")
	featurePRCmd.Flags().Bool("follow-up", false, "Open a new draft pull request for an item whose own merged into the feature's base branch, from a new branch off origin/<base> holding only the new commits (the user decides on a further pull request)")
	featurePublishCmd.Flags().String("manager", "", "Manager agent id (default: the store's, from bts multica setup)")
	featurePublishCmd.Flags().String("worker", "", "Worker agent id (default: the store's)")
	featureCmd.AddCommand(featurePublishCmd, featureDispatchCmd)
	featureDispatchCmd.Flags().String("via", "", "multica or orca (default: orca for a feature already dispatched to Orca, else multica)")
	featureDispatchCmd.Flags().String("agent", "claude", "With --via orca: the Orca agent id workers run")
	featureDispatchCmd.Flags().String("model", "", "With --via orca: the workers' model (default: your Orca settings)")
	featureDispatchCmd.Flags().Bool("yes", false, "With --via orca: start the workers (needed while orca.launch is ask)")
	featureDispatchCmd.Flags().Bool("dry-run", false, "With --via orca: show what would start, start nothing")
}

// dispatchOrca runs an Orca dispatch under orca.launch, from the
// coordinator's own session.
func dispatchOrca(cmd *cobra.Command, fid, dir string) ([]feature.Action, error) {
	agent, _ := cmd.Flags().GetString("agent")
	model, _ := cmd.Flags().GetString("model")
	yes, _ := cmd.Flags().GetBool("yes")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	policy := engine.OrcaLaunchAsk
	if root := cwdRoot(); root != "" {
		if s, err := engine.LoadSettings(root); err == nil {
			policy = s.Orca.LaunchPolicy()
		}
	}
	if policy == engine.OrcaLaunchOff {
		return nil, errors.New("orca.launch is off in .bts/config/settings.yaml: bts starts no Orca worker")
	}
	opts := feature.OrcaDispatchOptions{Dir: cwd, Agent: agent, Model: model, DryRun: dryRun}
	if !dryRun && policy == engine.OrcaLaunchAsk && !yes {
		opts.DryRun = true
		actions, err := feature.DispatchOrca(dir, opts)
		if err == nil {
			actions = append(actions, feature.Action{Note: true,
				What: fmt.Sprintf("orca.launch is ask: ask the user, and on their yes run `bts feature dispatch %s --via orca --yes`", fid)})
		}
		return actions, err
	}
	if !opts.DryRun && !orca.InOrca() {
		return nil, feature.ErrOutsideOrca
	}
	return feature.DispatchOrca(dir, opts)
}
