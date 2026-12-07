package engine

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #24 and #86: a task inserted new symbols, each under a `/** */` doc
// comment, right after `addReportSandbox`'s closing brace, and check task
// reported `addReportSandbox` changed though its own lines were byte for
// byte the same.  A doc comment at column 0 is no declaration, so it was
// read into the block above it: the new symbol's comment became a change
// to the symbol before.  A block comment is now left out of a
// declaration's text, as a line comment already was, and a declaration
// commented out at column 0 is no symbol.
func TestCheckTaskStructure_ADocCommentAddedAfterASymbolIsNotItsChange(t *testing.T) {
	before := "import { Stack } from \"./stack\";\n\n" +
		"/**\n * Adds the report sandbox.\n */\n" +
		"export function addReportSandbox(stack: Stack): void {\n  stack.add(\"sandbox\");\n}\n\n" +
		"export function other(): number {\n  return 1;\n}\n"
	root, recipeDir := scopeRepo(t, "lib/stack.ts", before)
	task := &state.Task{ID: "t-004", File: "lib/stack.ts", Action: "modify",
		ModifyScope: []string{"addSandboxNetwork", "SandboxNetworkProps"}}

	inserted := "\n/**\n * Props of the sandbox network.\n */\n" +
		"export interface SandboxNetworkProps {\n  cidr: string;\n}\n\n" +
		"/** Adds the sandbox network. */\n" +
		"export function addSandboxNetwork(props: SandboxNetworkProps): string {\n  return props.cidr;\n}\n" +
		"\n/*\nexport function legacyNetwork(): void {}\n*/\n"
	after := strings.Replace(before, "  stack.add(\"sandbox\");\n}\n", "  stack.add(\"sandbox\");\n}\n"+inserted, 1)
	writeScopeFile(t, root, "lib/stack.ts", after)
	if got := scopeViolations(t, CheckTaskStructure(root, recipeDir, task)); len(got) != 0 {
		t.Fatalf("only scoped symbols were added after addReportSandbox, whose lines are unchanged; got %v", got)
	}

	// A change to the symbol's own code still counts.
	writeScopeFile(t, root, "lib/stack.ts", strings.Replace(after, "stack.add(\"sandbox\");", "stack.add(\"sandbox-v2\");", 1))
	if got := scopeViolations(t, CheckTaskStructure(root, recipeDir, task)); strings.Join(got, ",") != "addReportSandbox" {
		t.Fatalf("a changed line of addReportSandbox is outside the scope, got %v", got)
	}
}
