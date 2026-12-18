package feature

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bts #322: the owner chose to review a feature of three items as one pull
// request, and bts printed that one pull request for the whole feature is
// not offered, next to a confirmed plan of one per item.  The feature now
// has a delivery mode; this slice records it, shows its shape, and refuses
// dispatch and feature pr for it until they can run it.

func threeItems(t *testing.T) (dir string) {
	t.Helper()
	dir, _ = newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("kit"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("screens"), Type: ptr("build"), DependsOn: &[]string{i1}})
	if _, err := AddItem(dir, ItemSpec{Title: ptr("nav"), Type: ptr("build"), DependsOn: &[]string{i2}}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func rawFeature(t *testing.T, dir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, FeatureFile))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func shapeText(t *testing.T, dir string) string {
	t.Helper()
	f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := Delivery(f)
	if d == nil {
		t.Fatal("no delivery shape")
	}
	return strings.Join(d.Lines, "\n")
}

// A feature with no delivery is per-item, written as before (schema 4, no
// key), and its shape names the other mode instead of refusing it.
func TestDelivery_PerItemIsTheDefaultAndWrittenAsBefore(t *testing.T) {
	dir := threeItems(t)
	m := rawFeature(t, dir)
	if _, ok := m["delivery"]; ok || m["schema"] != float64(Schema) {
		t.Errorf("a per-item feature has no delivery key and schema %d: %v %v", Schema, m["delivery"], m["schema"])
	}
	all := shapeText(t, dir)
	if strings.Contains(all, "is not offered") || !strings.Contains(all, "bts feature delivery") || !strings.Contains(all, "single-pr") {
		t.Errorf("the per-item shape names the single-pr mode:\n%s", all)
	}
}

// single-pr: one pull request, items in turn on one branch, nothing
// stacked or merged item by item; written with FeatureSchema.
func TestDelivery_SinglePRShape(t *testing.T) {
	dir := threeItems(t)
	if err := SetDelivery(dir, DeliverySinglePR, ""); err != nil {
		t.Fatal(err)
	}
	m := rawFeature(t, dir)
	if m["schema"] != float64(FeatureSchema) {
		t.Errorf("a feature with a delivery is written with schema %d, got %v", FeatureSchema, m["schema"])
	}
	f, _ := Load(dir)
	d := Delivery(f)
	all := strings.Join(d.Lines, "\n")
	if d.PRs != 1 || d.Mode != DeliverySinglePR || d.Restack {
		t.Errorf("one pull request, no restack: %+v", d)
	}
	for _, not := range []string{"stacked", "unmerged level", "Merge order", "restack", "one per item"} {
		if strings.Contains(all, not) {
			t.Errorf("the single-pr shape says %q:\n%s", not, all)
		}
	}
	for _, want := range []string{"1 draft pull request for the whole feature", "after i1, on the same branch", "do not run a one-pull-request feature yet"} {
		if !strings.Contains(all, want) {
			t.Errorf("the single-pr shape says %q:\n%s", want, all)
		}
	}

	// A skipped item is not in it; all skipped, no pull request.
	if err := DecideItem(dir, "i3", "skip", "not now"); err != nil {
		t.Fatal(err)
	}
	if all := shapeText(t, dir); !strings.Contains(all, "skipped: not in the pull request") || !strings.Contains(all, "2 items") {
		t.Errorf("a skipped item is left out:\n%s", all)
	}
	for _, id := range []string{"i1", "i2"} {
		_ = DecideItem(dir, id, "skip", "not now")
	}
	if all := shapeText(t, dir); !strings.Contains(all, "no pull request") {
		t.Errorf("every item skipped: no pull request:\n%s", all)
	}
}

// The mode is a setting: it leaves the confirmed plan as it was, and once
// the plan is confirmed it needs the user's words.
func TestSetDelivery_IsASettingThatNeedsTheUsersWordsOnceConfirmed(t *testing.T) {
	dir := threeItems(t)
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetDelivery(dir, DeliverySinglePR, ""); err == nil || !strings.Contains(err.Error(), "--answer") {
		t.Fatalf("a confirmed plan's delivery changes with the user's words: %v", err)
	}
	if err := SetDelivery(dir, DeliverySinglePR, "one PR, review takes long"); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if f.Delivery == nil || f.Delivery.Answer != "one PR, review takes long" {
		t.Errorf("the answer is kept: %+v", f.Delivery)
	}
	if _, err := ReadConfirmed(dir, f); err != nil {
		t.Errorf("the confirmation still reads: %v", err)
	}
	if p := Pending(dir, f); len(p) != 0 {
		t.Errorf("nothing pends confirmation: %v", p)
	}
	rev := f.Rev
	if err := SetDelivery(dir, DeliverySinglePR, "again"); err != nil {
		t.Fatal(err)
	}
	if g, _ := Load(dir); g.Rev != rev {
		t.Errorf("no change, no save: rev %d → %d", rev, g.Rev)
	}
	// Back to per-item: the key goes, and the schema returns to 4.
	if err := SetDelivery(dir, DeliveryPerItem, "per item after all"); err != nil {
		t.Fatal(err)
	}
	if m := rawFeature(t, dir); m["delivery"] != nil || m["schema"] != float64(Schema) {
		t.Errorf("per-item again: no key, schema %d: %v", Schema, m)
	}
}

func TestSetDelivery_Refusals(t *testing.T) {
	dir := threeItems(t)
	if err := SetDelivery(dir, "single", ""); err == nil || !strings.Contains(err.Error(), "single-pr") {
		t.Errorf("one vocabulary: %v", err)
	}
	// Dispatched: an Orca item record.
	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		f.Orca = &OrcaLink{Items: map[string]*OrcaItem{"i1": {}}}
		return "orca", nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := SetDelivery(dir, DeliverySinglePR, ""); err == nil || !strings.Contains(err.Error(), "dispatched") {
		t.Errorf("a dispatched feature keeps its delivery: %v", err)
	}
	dir2 := threeItems(t)
	if err := Close(dir2, "cancelled", "dropped"); err != nil {
		t.Fatal(err)
	}
	if err := SetDelivery(dir2, DeliverySinglePR, ""); err == nil {
		t.Error("a closed feature keeps its delivery")
	}
}

// What this build cannot run for a single-pr feature refuses before any
// side effect, naming the way out.
func TestSinglePR_DispatchAndPublishRefuse(t *testing.T) {
	dir := threeItems(t)
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetDelivery(dir, DeliverySinglePR, "one PR"); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	rev := f.Rev
	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: dir, DryRun: true}); err == nil || !strings.Contains(err.Error(), "delivers as one pull request") {
		t.Errorf("orca dispatch, even a dry run, refuses: %v", err)
	}
	if _, err := Dispatch(dir); err == nil || !strings.Contains(err.Error(), "per-item") {
		t.Errorf("multica dispatch refuses, naming the way out: %v", err)
	}
	if _, _, err := Publish(dir, "m", "w"); err == nil || !strings.Contains(err.Error(), "delivers as one pull request") {
		t.Errorf("publish refuses: %v", err)
	}
	if g, _ := Load(dir); g.Rev != rev || g.Orca != nil || g.Multica != nil {
		t.Errorf("nothing was written: %+v", g)
	}
}

// A second create with the same ticket returns the open feature; a
// --delivery it does not have is refused, not dropped.
func TestCreate_ATicketsFeatureWithAnotherDeliveryIsRefused(t *testing.T) {
	t.Setenv(StoreEnv, t.TempDir())
	o := CreateOptions{Title: "Kit", Ticket: "CU-1", Repo: &Repo{Key: "github.com/org/app"}, Base: "main"}
	if _, _, _, err := Create(o); err != nil {
		t.Fatal(err)
	}
	o.Delivery = DeliverySinglePR
	if _, _, _, err := Create(o); err == nil || !strings.Contains(err.Error(), "bts feature delivery") {
		t.Errorf("the open feature delivers per item: refused, naming the command: %v", err)
	}
	o.Ticket = "CU-2"
	_, f, _, err := Create(o)
	if err != nil || !f.SinglePR() {
		t.Errorf("a new feature takes --delivery: %+v %v", f, err)
	}
}
