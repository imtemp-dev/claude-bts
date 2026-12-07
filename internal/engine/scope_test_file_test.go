package engine

import (
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// bts #25: a modify task on a jest test file added a constant that only a
// new `test(...)` callback used, and check task reported the constant as
// used outside the scope.  A test is an anonymous callback (jest) or a
// test function nobody names in scope= (pytest, go test); adding tests is
// what a task on a test file is for.  In a test file the tests count as
// in scope, so they are no violation, and neither is what only they use.
func TestCheckTaskStructure_InATestFileTheTestsAreInScope(t *testing.T) {
	ts := "import { synth } from \"./helpers\";\n\n" +
		"export function sandboxVpcId(): string {\n  return synth().vpc;\n}\n\n" +
		"test(\"existing\", () => {\n  expect(sandboxVpcId()).toBe(\"vpc-1\");\n});\n"
	tsAfter := ts + "\nconst WAYS_OUT = [\"igw\", \"nat\"];\n\n" +
		"test(\"the sandbox VPC has no way out\", () => {\n  expect(WAYS_OUT).toHaveLength(2);\n});\n"

	root, recipeDir := scopeRepo(t, "test/sandbox.test.ts", ts)
	task := &state.Task{ID: "t-005", File: "test/sandbox.test.ts", Action: "modify", ModifyScope: []string{"sandboxVpcId"}}
	writeScopeFile(t, root, "test/sandbox.test.ts", tsAfter)
	if got := scopeViolations(t, CheckTaskStructure(root, recipeDir, task)); len(got) != 0 {
		t.Errorf("jest: a constant only a new test uses is in scope, got %v", got)
	}

	py := "from net import build\n\n\ndef make_vpc():\n    return build()\n\n\ndef test_existing():\n    assert make_vpc()\n"
	pyAfter := py + "\n\n_WAYS_OUT = (\"igw\", \"nat\")\n\n\ndef test_no_way_out():\n    assert len(_WAYS_OUT) == 2\n"
	root, recipeDir = scopeRepo(t, "tests/test_net.py", py)
	task = &state.Task{ID: "t-006", File: "tests/test_net.py", Action: "modify", ModifyScope: []string{"make_vpc"}}
	writeScopeFile(t, root, "tests/test_net.py", pyAfter)
	if got := scopeViolations(t, CheckTaskStructure(root, recipeDir, task)); len(got) != 0 {
		t.Errorf("pytest: a new test and what only it uses are in scope, got %v", got)
	}

	gosrc := "package net\n\nimport \"testing\"\n\nfunc newVPC() string {\n\treturn \"vpc\"\n}\n\nfunc TestExisting(t *testing.T) {\n\t_ = newVPC()\n}\n"
	goAfter := gosrc + "\nvar waysOut = []string{\"igw\", \"nat\"}\n\nfunc TestNoWayOut(t *testing.T) {\n\tif len(waysOut) != 2 {\n\t\tt.Fatal()\n\t}\n}\n"
	root, recipeDir = scopeRepo(t, "net/net_test.go", gosrc)
	task = &state.Task{ID: "t-007", File: "net/net_test.go", Action: "modify", ModifyScope: []string{"newVPC"}}
	writeScopeFile(t, root, "net/net_test.go", goAfter)
	if got := scopeViolations(t, CheckTaskStructure(root, recipeDir, task)); len(got) != 0 {
		t.Errorf("go test: a new test and what only it uses are in scope, got %v", got)
	}

	// Outside a test file, top-level code is still outside the scope.
	app := "export function sandboxVpcId(): string {\n  return \"vpc-1\";\n}\n"
	root, recipeDir = scopeRepo(t, "src/app.ts", app)
	task = &state.Task{ID: "t-008", File: "src/app.ts", Action: "modify", ModifyScope: []string{"sandboxVpcId"}}
	writeScopeFile(t, root, "src/app.ts", app+"\nconst WAYS_OUT = 2;\n\nconsole.log(WAYS_OUT);\n")
	if got := scopeViolations(t, CheckTaskStructure(root, recipeDir, task)); strings.Join(got, ",") != "WAYS_OUT" {
		t.Fatalf("in code, a constant top-level code uses is outside the scope, got %v", got)
	}
}
