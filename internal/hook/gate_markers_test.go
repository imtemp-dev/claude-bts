package hook

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
)

// markerHandlers names, for each completion marker, the function that
// decides it.
var markerHandlers = map[string]struct{ file, fn string }{
	engine.MarkerDone:          {"stop.go", "handleSpecDone"},
	engine.MarkerBuildDone:     {"stop_build.go", "buildSpecGate"},
	engine.MarkerImplementDone: {"stop.go", "handleImplementDone"},
	engine.MarkerFixDone:       {"stop.go", "handleFixDone"},
}

// gateCalls maps a check a handler calls to the gate it enforces, for the
// gates that are not named by a string literal at the call site.
// "EvaluateCompletionEvidence" is filled from the evaluator's own
// GateFailure literals, so a new completion-evidence gate needs no entry.
var gateCalls = map[string][]string{
	"LoadTaskState":             {"spec_before_code"},
	"LoadTestResults":           {"test_after_implement"},
	"testsCoverCurrentCode":     {"tests_cover_current_code"},
	"generatedCurrent":          {"generated_current"},
	"interrogateClean":          {"interrogate_clean"},
	"appProven":                 {"app_proven"},
	"reviewCriticalsProven":     {"review_criticals_proven"},
	"uncertaintiesResolved":     {"uncertainties_resolved"},
	"CheckDeviationSchema":      {"deviation_driver_required"},
	"CheckModifyScope":          {"modify_scope_respected"},
	"DirtyVerifiedDocs":         {"verify_after_modification"},
	"CheckFinalIsVerifiedDraft": {"final_is_verified_draft"},
	"ReadChangelog":             {"sync_check_before_final"},
	"SyncCheckOwed":             {"sync_check_before_final"},
}

// buildPreconditions are names buildSpecGate returns for a record it
// cannot read or a step not yet taken, not for a gate.
var buildPreconditions = map[string]bool{
	"decisions": true, "final_md": true, "evidence": true, "domain": true,
}

// The gates each completion handler checks are exactly the registry
// entries that carry its marker.  A gate is seen in a handler as a string
// literal passed to gateBlock or implementGate, as the string literal a
// buildSpecGate return names (buildGateName), or as a call listed in
// gateCalls.  This is
// the code end of the chain TestRecipeProtocol_CompletionListsNameEveryGate
// (internal/engine) continues into the rule: a gate added to a handler
// without a registry marker fails here, and once the marker is added the
// rule fails until it lists the gate (issue #23).
//
// A check written inline as a bare blockOutput, with no gate name and no
// listed call, is invisible here; the completion handlers' structural
// checks (a missing file, an unfinished task) are of that kind.
func TestGateRegistry_MarkersMatchHandlers(t *testing.T) {
	calls := gateCallsWithEngine(t)

	registry := map[string]engine.HardGate{}
	for _, g := range append(append([]engine.HardGate{}, engine.HardGates...), engine.InvariantGates...) {
		registry[g.ID] = g
	}

	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, h := range markerHandlers {
		if files[h.file] != nil {
			continue
		}
		f, err := parser.ParseFile(fset, h.file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files[h.file] = f
	}

	for marker, h := range markerHandlers {
		body := funcBody(files[h.file], h.fn)
		if body == nil {
			t.Errorf("%s: no func %s in %s", marker, h.fn, h.file)
			continue
		}
		seen := handlerGates(t, h.fn, body, calls)
		want := map[string]bool{}
		for id, g := range registry {
			for _, m := range g.Markers {
				if m == marker {
					want[id] = true
				}
			}
		}
		var unregistered, unmarked, absent []string
		for id := range seen {
			if _, ok := registry[id]; !ok {
				unregistered = append(unregistered, id)
			} else if !want[id] {
				unmarked = append(unmarked, id)
			}
		}
		for id := range want {
			if !seen[id] {
				absent = append(absent, id)
			}
		}
		sort.Strings(unregistered)
		sort.Strings(unmarked)
		sort.Strings(absent)
		if len(unregistered) > 0 {
			t.Errorf("%s: %s checks %v, which the gate registry does not list", marker, h.fn, unregistered)
		}
		if len(unmarked) > 0 {
			t.Errorf("%s: %s checks %v, whose registry entries do not carry %q", marker, h.fn, unmarked, marker)
		}
		if len(absent) > 0 {
			t.Errorf("%s: the registry marks %v as blocking it, but %s does not check them", marker, absent, h.fn)
		}
	}
}

// A gate that takes an override reaches the hook through gateBlock or
// implementGate, which read the override record; a check called directly
// blocks whatever the record says.  `bts recipe override grant` accepted
// interrogate_clean and app_proven for a fix recipe, and status and doctor
// reported them in force, while handleFixDone called the two checks
// directly and ignored the record (issue #165).  So a check listed in
// gateCalls whose gate is overridable must be passed to one of the two
// wrappers, under that gate's name.
//
// This sees calls only: the gates named by a string literal are already
// arguments of a wrapper, completion-evidence failures are not checked
// here (the TestStopSpecDone_ tests cover their overrides), and an inline
// blockOutput for an overridable gate is invisible, as it is to
// TestGateRegistry_MarkersMatchHandlers.  The handler tests, such as
// TestFixDone_TheUserCanFinishPastProveGatesOnRecord, are the behavioural
// check.
func TestGateRegistry_OverridableChecksReadTheOverride(t *testing.T) {
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for marker, h := range markerHandlers {
		f := files[h.file]
		if f == nil {
			var err error
			if f, err = parser.ParseFile(fset, h.file, nil, parser.SkipObjectResolution); err != nil {
				t.Fatal(err)
			}
			files[h.file] = f
		}
		body := funcBody(f, h.fn)
		if body == nil {
			t.Errorf("%s: no func %s in %s", marker, h.fn, h.file)
			continue
		}
		// wrappedBy maps every call made inside an argument of gateBlock or
		// implementGate to the gate that wrapper names.
		wrappedBy := map[*ast.CallExpr]string{}
		ast.Inspect(body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if name := calleeName(call.Fun); (name == "gateBlock" || name == "implementGate") && len(call.Args) >= 3 {
				gate, _ := stringLit(call.Args[2])
				for _, arg := range call.Args[3:] {
					ast.Inspect(arg, func(m ast.Node) bool {
						if inner, ok := m.(*ast.CallExpr); ok {
							wrappedBy[inner] = gate
						}
						return true
					})
				}
			}
			return true
		})
		ast.Inspect(body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := calleeName(call.Fun)
			for _, gate := range gateCalls[name] {
				if !engine.IsOverridableGate(gate) {
					continue
				}
				switch by, ok := wrappedBy[call]; {
				case !ok:
					t.Errorf("%s: %s calls %s without passing its result to implementGate or gateBlock, so this call does not read a recorded override of %s",
						marker, h.fn, name, gate)
				case by != gate:
					t.Errorf("%s: %s passes %s (gate %s) to a wrapper that names %q", marker, h.fn, name, gate, by)
				}
			}
			return true
		})
	}
}

func funcBody(f *ast.File, name string) *ast.BlockStmt {
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return fd.Body
		}
	}
	return nil
}

func handlerGates(t *testing.T, fn string, body *ast.BlockStmt, calls map[string][]string) map[string]bool {
	t.Helper()
	seen := map[string]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			name := calleeName(n.Fun)
			if (name == "gateBlock" || name == "implementGate") && len(n.Args) >= 3 {
				if id, ok := stringLit(n.Args[2]); ok {
					seen[id] = true
				} else if sel, ok := n.Args[2].(*ast.SelectorExpr); !ok || sel.Sel.Name != "Gate" {
					// f.Gate is a completion-evidence failure, counted
					// through EvaluateCompletionEvidence.  Anything else
					// hides a gate this test cannot name.
					t.Errorf("%s: %s is called with a gate that is not a string literal", fn, name)
				}
			}
			for _, id := range calls[name] {
				seen[id] = true
			}
		case *ast.ReturnStmt:
			if fn == "buildSpecGate" && len(n.Results) > 0 {
				if id, ok := buildGateName(n.Results[0]); ok && id != "" && !buildPreconditions[id] {
					seen[id] = true
				}
			}
		}
		return true
	})
	return seen
}

// buildGateName is the gate a buildSpecGate return names, as a string
// literal: block("gate", ...) or buildGates{gate: "gate", ...}.
func buildGateName(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.CallExpr:
		if calleeName(e.Fun) == "block" && len(e.Args) > 0 {
			return stringLit(e.Args[0])
		}
	case *ast.CompositeLit:
		for _, el := range e.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "gate" {
					return stringLit(kv.Value)
				}
			}
		}
	}
	return "", false
}

func calleeName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	}
	return ""
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// completionEvidenceGates reads the gate names engine.EvaluateCompletionEvidence
// can report: every `Gate: "..."` literal in completion_evidence.go.
func completionEvidenceGates(t *testing.T) []string {
	t.Helper()
	return engineGateLiterals(t, "completion_evidence.go")
}

// gateCallsWithEngine is gateCalls plus the engine functions whose gates
// are read from their source: EvaluateCompletionEvidence, and
// SpecRoundGates, which reports its own `Gate: "..."` literals and the
// evidence gates it passes on (handleSpecDone's step 2, bts #29).
func gateCallsWithEngine(t *testing.T) map[string][]string {
	t.Helper()
	evidence := completionEvidenceGates(t)
	calls := map[string][]string{
		"EvaluateCompletionEvidence": evidence,
		"SpecRoundGates":             append(engineGateLiterals(t, "spec_round_gates.go"), evidence...),
	}
	for k, v := range gateCalls {
		calls[k] = v
	}
	return calls
}

// engineGateLiterals reads every `Gate: "..."` literal in one file of
// internal/engine.
func engineGateLiterals(t *testing.T, file string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "engine", file), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Gate" {
			if id, ok := stringLit(kv.Value); ok {
				set[id] = true
			}
		}
		return true
	})
	if len(set) == 0 {
		t.Fatalf("%s names no gates; the parse is out of date", file)
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
