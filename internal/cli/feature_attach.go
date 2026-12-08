package cli

import (
	"fmt"
	"os"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/spf13/cobra"
)

var featureAttachCmd = &cobra.Command{
	Use:   "attach <feature>",
	Short: "Make this Claude session the coordinator of a feature's Orca run again (a new, resumed or other session)",
	Long: `Orca wakes only the session bound to a feature's run: the one whose dispatch
started the workers.  A session that is new, resumed or in another terminal
holds no run, so the workers' questions and reports would wake no one.

attach binds the feature's run to this session (orca orchestration run-use),
unless it holds it already, and records the bind.  A session that coordinates
another run is refused, since binding would leave that run's workers waking
no one; --switch moves it anyway, on the user's word.

Then it reports, without taking any mail: the coordinator's unhandled mail by
type, each item's worker, and each worker that reported before its answer
reached it, with the step that reaches it.  Run it from a Claude session Orca
runs, in the coordinator's worktree.`,
	Args:         cobra.ExactArgs(1),
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := feature.Find(args[0])
		if err != nil {
			return err
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		sw, _ := cmd.Flags().GetBool("switch")
		rep, err := feature.AttachOrca(dir, feature.AttachOrcaOptions{Dir: cwd, Switch: sw})
		if err != nil {
			return err
		}
		for _, l := range rep.Lines() {
			fmt.Println(l)
		}
		return nil
	},
}

func init() {
	featureCmd.AddCommand(featureAttachCmd)
	featureAttachCmd.Flags().Bool("switch", false, "Bind even when this session coordinates another run, which is left with no coordinator (the user's word)")
}
