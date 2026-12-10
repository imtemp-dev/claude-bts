package hook

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"sort"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/engine"
)

// A handler checks some gates only for one recipe type, inside
// `if recipe.Type == "..."`: falsifier_assigned and the sync-check gate for
// a blueprint, the falsifier gates for a build recipe.  The registry
// records that in Types, and `bts recipe override grant` reads it to refuse
// an override no gate would read (issue #176).  So the guards in the
// handlers and the registry's Types must say the same thing.
//
// The test reads a guard in one shape only: `if recipe.Type == "<type>"`
// on the handler's recipe parameter, with no else branch that checks a
// gate and no return at the top of its body.  Any other read of a Type
// field in a handler (a !=, a switch, a variable, an alias of the recipe,
// a message) fails here, because the test cannot tell which gates it
// limits.  It does not see a test of the type inside a helper the handler
// hands the recipe to (`if isBlueprint(recipe)`); no handler has one
// today.
func TestGateRegistry_TypeGuardsMatchRegistry(t *testing.T) {
	calls := map[string][]string{"EvaluateCompletionEvidence": completionEvidenceGates(t)}
	for k, v := range gateCalls {
		calls[k] = v
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	// guards[gate] holds, for each handler that checks the gate, the type
	// its check is guarded by, or "" when it is checked for every type.
	guards := map[string]map[string]bool{}
	for marker, h := range markerHandlers {
		f := files[h.file]
		if f == nil {
			var err error
			if f, err = parser.ParseFile(fset, h.file, nil, parser.SkipObjectResolution); err != nil {
				t.Fatal(err)
			}
			files[h.file] = f
		}
		fd := handlerDecl(f, h.fn)
		if fd == nil {
			t.Errorf("%s: no func %s in %s", marker, h.fn, h.file)
			continue
		}
		recipe := recipeParams(fd)
		guardedBy := map[string]string{}
		read := map[*ast.SelectorExpr]bool{}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			ifs, ok := n.(*ast.IfStmt)
			if !ok {
				return true
			}
			sel, typ, ok := typeGuard(ifs.Cond, recipe)
			if !ok {
				return true
			}
			read[sel] = true
			for _, s := range ifs.Body.List {
				if _, isReturn := s.(*ast.ReturnStmt); isReturn {
					t.Errorf("%s: %s returns at the top of its guard for %q, so the gates after it are checked only for the other types, which Types cannot say",
						marker, h.fn, typ)
				}
			}
			if ifs.Else != nil {
				if inElse := handlerGates(t, h.fn, &ast.BlockStmt{List: []ast.Stmt{ifs.Else}}, calls); len(inElse) > 0 {
					t.Errorf("%s: %s checks %v in the else branch of a condition on the recipe's type, which Types cannot say",
						marker, h.fn, sortedKeys(inElse))
				}
			}
			for g := range handlerGates(t, h.fn, ifs.Body, calls) {
				guardedBy[g] = typ
			}
			return true
		})
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Type" && !read[sel] {
				t.Errorf("%s: %s reads %s at %s outside `if recipe.Type == \"<type>\"` on its recipe parameter, so this test cannot tell which gates it limits",
					marker, h.fn, exprString(sel), fset.Position(sel.Pos()))
			}
			return true
		})
		for g := range handlerGates(t, h.fn, fd.Body, calls) {
			if guards[g] == nil {
				guards[g] = map[string]bool{}
			}
			guards[g][guardedBy[g]] = true
		}
	}

	for _, g := range append(append([]engine.HardGate{}, engine.HardGates...), engine.InvariantGates...) {
		seen := guards[g.ID]
		if len(seen) == 0 {
			if len(g.Types) > 0 {
				t.Errorf("%s: the registry limits it to %v, but no completion handler checks it", g.ID, g.Types)
			}
			continue
		}
		if seen[""] {
			if len(seen) > 1 {
				t.Errorf("%s: one handler checks it for every type and another only for %v; Types cannot say both", g.ID, sortedKeys(seen))
			} else if len(g.Types) > 0 {
				t.Errorf("%s: the registry limits it to %v, but its handler checks it for every recipe type", g.ID, g.Types)
			}
			continue
		}
		want := append([]string{}, g.Types...)
		sort.Strings(want)
		if got := sortedKeys(seen); !slices.Equal(got, want) {
			t.Errorf("%s: its handler checks it only for %v, but the registry's Types say %v", g.ID, got, want)
		}
	}
}

// handlerDecl finds a function declaration by name.
func handlerDecl(f *ast.File, name string) *ast.FuncDecl {
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return fd
		}
	}
	return nil
}

// recipeParams names a function's *state.RecipeState parameters.
func recipeParams(fd *ast.FuncDecl) map[string]bool {
	out := map[string]bool{}
	for _, p := range fd.Type.Params.List {
		star, ok := p.Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "RecipeState" {
			for _, n := range p.Names {
				out[n.Name] = true
			}
		}
	}
	return out
}

// typeGuard reads a condition of the shape `recipe.Type == "build"`, for a
// recipe parameter: the selector it reads and the type it tests for.
func typeGuard(cond ast.Expr, recipe map[string]bool) (sel *ast.SelectorExpr, typ string, ok bool) {
	be, isBin := cond.(*ast.BinaryExpr)
	if !isBin || be.Op != token.EQL {
		return nil, "", false
	}
	sel, isSel := be.X.(*ast.SelectorExpr)
	if !isSel || sel.Sel.Name != "Type" {
		return nil, "", false
	}
	if id, isID := sel.X.(*ast.Ident); !isID || !recipe[id.Name] {
		return nil, "", false
	}
	lit, isLit := stringLit(be.Y)
	if !isLit {
		return nil, "", false
	}
	return sel, lit, true
}

// exprString renders a selector such as recipe.Type for a message.
func exprString(sel *ast.SelectorExpr) string {
	if id, ok := sel.X.(*ast.Ident); ok {
		return id.Name + "." + sel.Sel.Name
	}
	return "a ." + sel.Sel.Name + " field"
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
