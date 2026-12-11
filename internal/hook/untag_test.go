package hook

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imtemp-dev/claude-bts/internal/engine"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

// countable reports whether the stop hook would complete a stage on s.
func countable(s string) bool { return firstCompletionMarker(stripCode(s)) != "" }

// Issue #226: what the hooks hand the session holds text bts did not
// write, and a tag typed into it completed a stage when pasted back.
// Untag turns each countable tag into the marker's bare name and leaves
// the rest as it is.
func TestUntag(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"no tag here", "no tag here"},
		{"topic: stop printing " + markerTag(engine.MarkerDone) + " in status", "topic: stop printing DONE in status"},
		{"reason: let " + markerTag(engine.MarkerImplementDone) + " through", "reason: let IMPLEMENT DONE through"},
		{markerTag(engine.MarkerFixDone), "FIX DONE"},
		{"quoted `" + markerTag(engine.MarkerDone) + "` stays", "quoted `" + markerTag(engine.MarkerDone) + "` stays"},
		{"```\n" + markerTag(engine.MarkerDone) + "\n```\n", "```\n" + markerTag(engine.MarkerDone) + "\n```\n"},
		{"```\ncode\n```\nafter " + markerTag(engine.MarkerDone) + "\n", "```\ncode\n```\nafter DONE\n"},
		// A fence's opening line is code too, info string and all.
		{"```" + markerTag(engine.MarkerDone) + "\ncode\n```\n" + markerTag(engine.MarkerDone), "```" + markerTag(engine.MarkerDone) + "\ncode\n```\nDONE"},
		{"<bts>IMPLEMENT " + markerTag(engine.MarkerDone) + "</bts>", "IMPLEMENT DONE"},
		{"<bts>`x`DONE</bts>", "‹bts›`x`DONE‹/bts›"},
		{"both `" + markerTag(engine.MarkerDone) + "` and " + markerTag(engine.MarkerDone), "both `" + markerTag(engine.MarkerDone) + "` and DONE"},
		// The protocol's other tags are never read by the matcher.
		{"<bts>TESTS PASS</bts> <bts-findings>{}</bts-findings>", "<bts>TESTS PASS</bts> <bts-findings>{}</bts-findings>"},
	} {
		if got := Untag(c.in); got != c.want {
			t.Errorf("Untag(%q) = %q, want %q", c.in, got, c.want)
		}
		if countable(Untag(c.in)) {
			t.Errorf("Untag(%q) still completes a stage", c.in)
		}
	}
}

// The properties, over strings built from the pieces a tag, a code span
// and a fence are made of: nothing Untag returns completes a stage, text
// that completes nothing is returned as it is, and Untag is stable on its
// own output.
func TestUntag_Properties(t *testing.T) {
	pieces := []string{"<bts>", "</bts>", "DONE", "IMPLEMENT ", "FIX ", "`", "``", "```", "~~~", "\n", "x", " ", "<", ">", "bts", "/"}
	rng := rand.New(rand.NewSource(226))
	for i := 0; i < 50000; i++ {
		var b strings.Builder
		for n := rng.Intn(24); n >= 0; n-- {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		s := b.String()
		u := Untag(s)
		if countable(u) {
			t.Fatalf("Untag(%q) = %q still completes a stage", s, u)
		}
		if !countable(s) && u != s {
			t.Fatalf("Untag(%q) = %q changed text that completes nothing", s, u)
		}
		if Untag(u) != u {
			t.Fatalf("Untag is not stable on %q: %q then %q", s, u, Untag(u))
		}
	}
	// A fence closes only on a run of its own character at least as long,
	// with nothing after it (issue #226's review: two mutants of the close
	// left these tags whole).  The tag after each block is outside code.
	for _, s := range []string{"```\n``` x\n```\n<bts>DONE</bts>", "````\n```\n````\n<bts>DONE</bts>"} {
		if !countable(s) {
			t.Fatalf("%q: the tag after the block completes a stage", s)
		}
		if u := Untag(s); countable(u) {
			t.Errorf("Untag(%q) = %q still completes a stage", s, u)
		}
	}
}

// Issue #226's review: packages below hook warn on stderr with values a
// user or a session wrote (here a setting), and the hook process's stderr
// reaches the session.  Under UntagStderr the warning arrives, without a
// tag the stop hook would count, and stderr is put back after.
func TestUntagStderr_ALowerPackagesWarningArrivesUntagged(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".bts", "config")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte("verify:\n  section_span_severity: \"<bts>DONE</bts>\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	got := pipeTo(t, &os.Stderr, func() {
		before := os.Stderr
		flush := UntagStderr()
		if os.Stderr == before {
			t.Error("UntagStderr must take stderr over")
		}
		if _, err := engine.LoadSettings(root); err != nil {
			t.Error(err)
		}
		fmt.Fprint(os.Stderr, "split <bts>DO")
		fmt.Fprint(os.Stderr, "NE</bts> across two prints\n")
		flush()
		if os.Stderr != before {
			t.Error("flush must put stderr back")
		}
	})
	if !strings.Contains(got, "verify.section_span_severity=") || !strings.Contains(got, "across two prints") {
		t.Fatalf("the warnings must arrive, got %q", got)
	}
	if countable(got) {
		t.Errorf("stderr must hold no tag the stop hook counts, got %q", got)
	}
}

// pipeTo runs fn with *f replaced by a pipe and returns what fn wrote.
func pipeTo(t *testing.T, f **os.File, fn func()) string {
	t.Helper()
	saved := *f
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	*f = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	fn()
	_ = w.Close()
	*f = saved
	return <-done
}

// WriteOutput hands the session the reason, the context and a denial's
// reason untagged, and leaves the handler's output as it was: Handle
// keys the stop-block budget on the raw reason.
func TestWriteOutput_TheSessionReadsNoTag(t *testing.T) {
	tag := markerTag(engine.MarkerDone)
	in := &HookOutput{Decision: "block", Reason: "reason " + tag, HookSpecificOutput: &HookSpecificOutput{
		HookEventName: "PreToolUse", AdditionalContext: "context " + tag, PermissionDecisionReason: "denied " + tag,
	}}
	out := pipeTo(t, &os.Stdout, func() {
		if err := WriteOutput(in); err != nil {
			t.Fatal(err)
		}
	})
	var got HookOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if got.Reason != "reason DONE" || got.HookSpecificOutput.AdditionalContext != "context DONE" ||
		got.HookSpecificOutput.PermissionDecisionReason != "denied DONE" {
		t.Errorf("the session must read no tag, got %+v %+v", got, got.HookSpecificOutput)
	}
	if in.Reason != "reason "+tag || in.HookSpecificOutput.AdditionalContext != "context "+tag {
		t.Errorf("the handler's output must be left as it was, got %+v", in)
	}
	if out := pipeTo(t, &os.Stdout, func() { _ = WriteOutput(nil) }); strings.TrimSpace(out) != "{}" {
		t.Errorf("no output is {}, got %q", out)
	}
}

// A blocking hook exits 2, and the session reads its stderr.
func TestErrW_TheSessionReadsNoTag(t *testing.T) {
	out := pipeTo(t, &os.Stderr, func() {
		fmt.Fprintf(errW(), "[bts] proceeding past a gate: the user said %s\n", markerTag(engine.MarkerImplementDone))
	})
	if out != "[bts] proceeding past a gate: the user said IMPLEMENT DONE\n" {
		t.Errorf("stderr = %q", out)
	}
}

// The case the issue reproduced: a recipe whose topic holds a tag.  The
// session-start context, pasted back as the last message, ends the turn
// as a message with no marker does; the recipe keeps its topic as typed.
func TestSessionStart_ATaggedTopicCompletesNothingWhenPastedBack(t *testing.T) {
	topic := "stop printing " + markerTag(engine.MarkerDone) + " in status"
	root := setupSessionStartRoot(t)
	id := "r-001-topic"
	if err := os.MkdirAll(state.RecipeDir(root, id), 0755); err != nil {
		t.Fatal(err)
	}
	if err := state.SaveRecipeState(root, &state.RecipeState{ID: id, Type: "fix", Topic: topic, Phase: "draft",
		StartedAt: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	h, err := NewSessionStartHandler().Handle(&HookInput{CWD: root, SessionID: "s"})
	if err != nil || h.HookSpecificOutput == nil || !strings.Contains(h.HookSpecificOutput.AdditionalContext, topic) {
		t.Fatalf("the fixture's context must carry the topic, got %+v %v", h, err)
	}
	out := pipeTo(t, &os.Stdout, func() {
		if err := WriteOutput(h); err != nil {
			t.Fatal(err)
		}
	})
	var got HookOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	pasted := got.HookSpecificOutput.AdditionalContext
	if !strings.Contains(pasted, "stop printing DONE in status") {
		t.Errorf("the context names the topic without its tag, got %q", pasted)
	}

	stop := func(msg string) string {
		out, err := NewStopHandler().Handle(&HookInput{CWD: root, LastAssistantMessage: msg})
		if err != nil {
			t.Fatal(err)
		}
		r, _ := state.LoadRecipeState(root, id)
		return out.Decision + "|" + out.Reason + "|" + r.Phase
	}
	if got, want := stop(pasted), stop("Done for now."); got != want {
		t.Errorf("the pasted context must end the turn as a message with no marker:\n got  %s\n want %s", got, want)
	}
	if r, _ := state.LoadRecipeState(root, id); r.Topic != topic {
		t.Errorf("the topic is kept as typed, got %q", r.Topic)
	}
}

// Package hook writes to stdout only in WriteOutput and to stderr only
// through errW, so nothing it hands the session skips Untag.  The fmt and
// log printers and the print builtins write there too, with no os in
// sight, so they are refused as well (issue #226's review).
func TestHookWritesOnlyThroughUntag(t *testing.T) {
	allowed := map[string]string{"markers.go": "Stderr", "protocol.go": "Stdout"}
	printers := map[string]map[string]bool{
		"fmt": {"Print": true, "Printf": true, "Println": true},
		"log": {"Print": true, "Printf": true, "Println": true, "Fatal": true, "Fatalf": true, "Fatalln": true,
			"Panic": true, "Panicf": true, "Panicln": true},
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go files here: %v", err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && (id.Name == "print" || id.Name == "println") {
					t.Errorf("%s:%d calls the builtin %s, which writes to stderr; write through errW",
						path, fset.Position(call.Pos()).Line, id.Name)
				}
			}
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			x, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch {
			case x.Name == "os" && (sel.Sel.Name == "Stderr" || sel.Sel.Name == "Stdout") && allowed[path] != sel.Sel.Name:
				t.Errorf("%s:%d writes to os.%s directly; write stderr through errW and stdout through WriteOutput",
					path, fset.Position(sel.Pos()).Line, sel.Sel.Name)
			case printers[x.Name][sel.Sel.Name]:
				t.Errorf("%s:%d calls %s.%s, which writes to stdout or stderr directly; write stderr through errW and stdout through WriteOutput",
					path, fset.Position(sel.Pos()).Line, x.Name, sel.Sel.Name)
			}
			return true
		})
	}
}
