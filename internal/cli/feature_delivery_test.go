package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
	"github.com/imtemp-dev/claude-bts/internal/review"
)

// chainedFeature makes an unconfirmed feature whose three build items form
// a chain, each depending on the one before (bts #40's trial shape).
func chainedFeature(t *testing.T, key string) (dir, id string, items []string) {
	t.Helper()
	dir, f, _, err := feature.Create(feature.CreateOptions{Title: "chained", Repo: &feature.Repo{Key: key}, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, feature.IntentFile), []byte("# Intent\n\nThree steps.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for i, title := range []string{"one", "two", "three"} {
		typ := "build"
		spec := feature.ItemSpec{Title: &title, Type: &typ}
		if i > 0 {
			spec.DependsOn = &[]string{items[i-1]}
		}
		it, err := feature.AddItem(dir, spec)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, it)
	}
	return dir, f.ID, items
}

// bts #40: before the user confirms a plan, `bts feature status` states
// what the plan will deliver: one draft pull request per item, the base
// each starts on or what it waits for, and the merge order.  The trial
// confirmed a three-item chain without being told it meant three stacked
// pull requests.
func TestFeatureStatus_StatesTheDeliveryShape(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, fid, its := chainedFeature(t, "local/delivery")
	t.Chdir(t.TempDir())
	t.Cleanup(func() { resetFlags(featureStatusCmd) }) // cobra keeps --json for the next test
	i1, i2, i3 := its[0], its[1], its[2]

	out, err := runOutput(t, featureStatusCmd, "feature", "status", fid)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Delivery: 3 draft pull requests, one per item",
		"  " + i1 + "  on main",
		"  " + i2 + "  stacked on " + i1 + "'s branch",
		"  " + i3 + "  starts after " + i1 + " merges (at most 2 unmerged levels), then stacked on " + i2 + "'s branch",
		"Merge order: " + i1 + " → " + i2 + " → " + i3,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status must state %q:\n%s", want, out)
		}
	}

	out, err = runOutput(t, featureStatusCmd, "feature", "status", fid, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("status --json: %v\n%s", err, out)
	}
	d, _ := s["delivery"].(map[string]any)
	if d == nil {
		t.Fatalf("status --json must carry delivery:\n%s", out)
	}
	if items, _ := d["items"].([]any); len(items) != 3 {
		t.Errorf("delivery has one entry per item, got %v", d["items"])
	}
	if lines, _ := d["lines"].([]any); len(lines) == 0 {
		t.Errorf("delivery carries the lines status prints, got %v", d["lines"])
	}
}

// bts #40: a depth change alters a confirmed plan's delivery shape without
// a new confirmation, so `bts feature stack-depth` says what the plan now
// delivers, on stderr beside its notice; stdout stays empty for scripts.
func TestStackDepthPrintsTheNewShape(t *testing.T) {
	t.Setenv(feature.StoreEnv, t.TempDir())
	dir, fid, its := chainedFeature(t, "local/delivery-depth")
	if _, err := feature.Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	out, runErr := runOutput(t, featureStackDepthCmd, "feature", "stack-depth", fid, "3")
	_ = w.Close()
	os.Stderr = saved
	notice, _ := io.ReadAll(r)
	if runErr != nil || out != "" {
		t.Fatalf("stack-depth 3: %v, stdout %q", runErr, out)
	}
	for _, want := range []string{
		"the confirmed plan now delivers:",
		"  " + its[2] + "  stacked on " + its[1] + "'s branch",
	} {
		if !strings.Contains(string(notice), want) {
			t.Errorf("stack-depth must state %q:\n%s", want, notice)
		}
	}
}

// bts #40: the feature's review page draws the delivery shape bts derived,
// so the brief carries its lines and a section that asks for them, as
// `bts review page --feature` prints it and as --json emits it.
func TestFeatureReviewPage_BriefCarriesTheDeliveryShape(t *testing.T) {
	root := newRecipeFixture(t, "r-host", "scoping", 0, 0, nil)
	for _, k := range review.KitFiles {
		p := filepath.Join(root, k)
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		_ = os.WriteFile(p, []byte("/* kit */"), 0644)
	}
	t.Setenv(feature.StoreEnv, t.TempDir())
	_, fid, its := chainedFeature(t, "local/delivery-page")
	t.Chdir(root)
	// cobra keeps --json and the inherited --feature for the next test.
	t.Cleanup(func() { resetFlags(reviewPageCmd); resetFlags(reviewCmd) })
	stacked := its[1] + "  stacked on " + its[0] + "'s branch"

	out, err := runOutput(t, reviewPageCmd, "review", "page", "--feature", fid, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var b map[string]any
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("review page --json: %v\n%s", err, out)
	}
	lines, _ := b["delivery"].([]any)
	found := false
	for _, l := range lines {
		if s, _ := l.(string); strings.Contains(s, stacked) {
			found = true
		}
	}
	if !found {
		t.Errorf("the brief must carry the delivery lines (%q), got %v", stacked, b["delivery"])
	}
	section := false
	for _, s := range b["sections"].([]any) {
		if str, _ := s.(string); strings.Contains(str, "brief.delivery") {
			section = true
		}
	}
	if !section {
		t.Errorf("the feature's sections must ask for the delivery shape, got %v", b["sections"])
	}

	out, err = runOutput(t, reviewPageCmd, "review", "page", "--feature", fid)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, stacked) {
		t.Errorf("the printed brief must carry the delivery lines:\n%s", out)
	}
}
