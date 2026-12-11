package cli

import (
	"fmt"
	"os"

	"github.com/imtemp-dev/claude-bts/internal/hook"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(hookCmd)
}

var hookCmd = &cobra.Command{
	Use:    "hook <event-name>",
	Short:  "Handle Claude Code lifecycle events (called by hooks)",
	Args:   cobra.ExactArgs(1),
	Hidden: true, // Not for direct user invocation
	RunE:   runHook,
}

func runHook(cmd *cobra.Command, args []string) error {
	// Everything the hook process writes to stderr goes through
	// hook.Untag, whichever package writes it: a blocking hook's stderr
	// reaches the session, and a tag in it would complete a stage when
	// pasted back (issue #226).  os.Exit skips defers, so the funnel is
	// flushed before it.
	flush := hook.UntagStderr()
	code := hookExit(args[0])
	flush()
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// hookExit handles one hook event and returns the process's exit code:
// 1 for a payload that cannot be read, 2 for a block, else 0.
func hookExit(event string) int {
	input, err := hook.ReadInputFor(event)
	if err != nil {
		// Not silent: a payload Claude Code changed would otherwise switch
		// every hook off with no trace (plan N11, AGEN-78).  Exit 1 is a
		// non-blocking hook error, which Claude Code reports and goes on.
		fmt.Fprintln(os.Stderr, payloadErrorMessage(event, err))
		return 1
	}

	// Override event name from CLI arg (hook scripts pass it)
	input.HookEventName = event

	registry := hook.NewRegistry(
		hook.NewSessionStartHandler(),
		hook.NewPreCompactHandler(),
		hook.NewPreToolUseHandler(),
		hook.NewPostToolUseHandler(),
		hook.NewPostToolUseFailureHandler(),
		hook.NewStopHandler(),
		hook.NewSessionEndHandler(),
		hook.NewSubagentStartHandler(),
		hook.NewSubagentStopHandler(),
		hook.NewUserPromptSubmitHandler(),
		// User-level (`bts pages setup`): runs in every session, bts
		// project or not.
		hook.NewArtifactGuardHandler(),
	)

	output, err := registry.Dispatch(input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bts hook error: %v\n", err)
		return 0 // Always exit 0 to not break Claude Code
	}

	if err := hook.WriteOutput(output); err != nil {
		return 0
	}

	// Exit 2 if blocking
	if output.Decision == "block" {
		return 2
	}
	return 0
}

// payloadErrorMessage is the stderr line for a hook payload bts could not
// read.
func payloadErrorMessage(event string, err error) string {
	return fmt.Sprintf("[bts] the %s hook payload could not be read (%v); bts did nothing for this event. "+
		"If Claude Code changed its hook payload, update bts.", event, err)
}
