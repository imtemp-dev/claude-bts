package feature

import (
	"strings"
	"testing"
	"time"
)

// bts #147: feature dispatch started every ready item at once, and on one
// machine they shared one simulator, one database, CPU and disk.  A
// feature's max_active caps the items in flight; the rest wait, queued,
// for a later dispatch.

func TestDispatchOrca_MaxActiveQueuesTheRest(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	var ids []string
	for _, title := range []string{"one", "two", "three", "four"} {
		id, _ := AddItem(dir, ItemSpec{Title: ptr(title), Type: ptr("build")})
		ids = append(ids, id)
	}
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetMaxActive(dir, 2); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}

	acts, err := DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != 2 || fo.startedFor(f, ids[0]) == nil || fo.startedFor(f, ids[1]) == nil {
		t.Fatalf("two of four start under max_active 2: %q", fo.starts)
	}
	text := actionText(acts)
	for _, id := range ids[2:] {
		if !strings.Contains(text, id+": queued: 2 of 2 slots in use (starting: "+ids[0]+", "+ids[1]+")") {
			t.Errorf("%s must be queued, naming the items in flight:\n%s", id, text)
		}
	}
	if _, err := DispatchOrca(dir, opts); err != nil || len(fo.starts) != 2 {
		t.Fatalf("a worker that has not claimed yet still holds its slot: %d starts, %v", len(fo.starts), err)
	}

	// i1's worker claims (an open attempt holds the slot), then finishes:
	// a done item waits for its merge without holding one.
	writeAttempt(t, dir, ids[0], 1, "", "", "")
	if _, err := DispatchOrca(dir, opts); err != nil || len(fo.starts) != 2 {
		t.Fatalf("an open attempt holds its slot: %d starts, %v", len(fo.starts), err)
	}
	writeAttempt(t, dir, ids[0], 1, "complete", "done", "gate")
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if len(fo.starts) != 3 || fo.startedFor(f, ids[2]) == nil {
		t.Fatalf("a done item frees its slot for the next queued one: %q", fo.starts)
	}

	// Lowering the limit below what is in flight starts nothing.
	if err := SetMaxActive(dir, 1); err != nil {
		t.Fatal(err)
	}
	acts, err = DispatchOrca(dir, opts)
	if err != nil || len(fo.starts) != 3 || !strings.Contains(actionText(acts), ids[3]+": queued: 2 of 1 slots in use") {
		t.Fatalf("over the limit nothing starts: %d starts, %v\n%s", len(fo.starts), err, actionText(acts))
	}
}

// Queued items start by stage, then in plan order: the plan's order is
// the order items were added, which is not the order they can start in.
func TestDispatchOrca_MaxActiveStartsByStage(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	a, _ := AddItem(dir, ItemSpec{Title: ptr("a"), Type: ptr("build")})
	b, _ := AddItem(dir, ItemSpec{Title: ptr("b"), Type: ptr("build")})
	d, _ := AddItem(dir, ItemSpec{Title: ptr("d"), Type: ptr("build")})
	if err := EditItem(dir, a, ItemSpec{DependsOn: &[]string{d}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, d, 1, "complete", "done", "gate")
	writePR(t, dir, d, 1, "bd", "main")
	if err := SetMaxActive(dir, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: "/coord"}); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != 1 || fo.startedFor(f, b) == nil {
		t.Fatalf("the stage-1 item %s starts before the stage-2 item %s: %q", b, a, fo.starts)
	}
}

// A dry run counts the slots as a real dispatch does, and saves nothing.
func TestDispatchOrca_MaxActiveDryRun(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	for _, title := range []string{"one", "two", "three"} {
		_, _ = AddItem(dir, ItemSpec{Title: ptr(title), Type: ptr("build")})
	}
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetMaxActive(dir, 2); err != nil {
		t.Fatal(err)
	}
	acts, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: "/coord", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	text := actionText(acts)
	f, _ := Load(dir)
	if len(fo.starts) != 0 || f.Orca != nil || strings.Count(text, "would be started") != 2 || strings.Count(text, "queued:") != 1 {
		t.Fatalf("a dry run shows two starts and one queued, and saves nothing:\n%s", text)
	}
}

// A restarted worker that has not claimed yet is started once, not again
// at every dispatch, and holds its slot meanwhile.
func TestDispatchOrca_ARestartIsMadeOnce(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetMaxActive(dir, 1); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, i1, 1, "cancelled", "cancelled", "gate")
	var acts []Action
	for i := 0; i < 3; i++ {
		var err error
		if acts, err = DispatchOrca(dir, opts); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := Load(dir)
	if len(fo.starts) != 2 || f.Orca.Items[i1].Starts != 2 || fo.startedFor(f, i2) != nil {
		t.Fatalf("one restart, and it holds the only slot: %d starts, %+v", len(fo.starts), f.Orca.Items[i1])
	}
	text := actionText(acts)
	if !strings.Contains(text, i2+": queued: 1 of 1 slots in use (in flight: "+i1+")") || !strings.Contains(text, i1+": restart pending: worker ctx_2") {
		t.Errorf("i2 is queued behind the restarted i1, and i1's pending restart is named:\n%s", text)
	}

	// Past the grace the restart no longer holds the slot, and it is made
	// once more, not at every dispatch.
	agePending(t, dir, i1)
	for i := 0; i < 2; i++ {
		if _, err := DispatchOrca(dir, opts); err != nil {
			t.Fatal(err)
		}
	}
	f, _ = Load(dir)
	if len(fo.starts) != 3 || f.Orca.Items[i1].Starts != 3 {
		t.Fatalf("after the grace the restart is made once: %d starts, %+v", len(fo.starts), f.Orca.Items[i1])
	}
}

// The limit is a setting: no confirmation, 0 clears it, a negative is
// refused; status names what is in flight and what is queued.
func TestMaxActive_SettingAndStatus(t *testing.T) {
	newFakeMultica(t)
	newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetMaxActive(dir, -1); err == nil {
		t.Error("a negative limit must be refused")
	}
	if err := SetMaxActive(dir, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: "/coord"}); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	s, err := Derive(dir, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Pending) != 0 {
		t.Errorf("the limit needs no confirmation: %v", s.Pending)
	}
	if err := MarkQueued(dir, f, s); err != nil {
		t.Fatal(err)
	}
	if s.MaxActive != 1 || strings.Join(s.InFlight, ",") != i1 || !strings.HasPrefix(s.item(i2).Waits, "queued: 1 of 1 slots in use") {
		t.Fatalf("status must name the limit, what is in flight and what is queued: %d %v %q", s.MaxActive, s.InFlight, s.item(i2).Waits)
	}
	if err := SetMaxActive(dir, 0); err != nil {
		t.Fatal(err)
	}
	if f, _ := Load(dir); f.MaxActive != 0 {
		t.Errorf("0 clears the limit: %d", f.MaxActive)
	}
}

// agePending moves the item's latest worker start past startGrace.
func agePending(t *testing.T, dir, item string) {
	t.Helper()
	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		f.Orca.Items[item].At = time.Now().Add(-startGrace - time.Minute).UTC().Format(time.RFC3339)
		return "aged", nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A first worker that never claims its item frees its slot after the
// grace, and dispatch says so instead of leaving it silent.
func TestDispatchOrca_AnUnclaimedStartIsNamedAfterTheGrace(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetMaxActive(dir, 1); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	agePending(t, dir, i1)
	acts, err := DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != 2 || fo.startedFor(f, i2) == nil || !strings.Contains(actionText(acts), i1+": worker ctx_1") {
		t.Fatalf("i2 takes the slot and i1's silent worker is named: %d starts\n%s", len(fo.starts), actionText(acts))
	}
}

// With no limit, ready items start by stage too, and a pending restart is
// made once.
func TestDispatchOrca_NoLimitStartsByStageAndRestartsOnce(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	a, _ := AddItem(dir, ItemSpec{Title: ptr("a"), Type: ptr("build")})
	b, _ := AddItem(dir, ItemSpec{Title: ptr("b"), Type: ptr("build")})
	d, _ := AddItem(dir, ItemSpec{Title: ptr("d"), Type: ptr("build")})
	if err := EditItem(dir, a, ItemSpec{DependsOn: &[]string{d}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, d, 1, "complete", "done", "gate")
	writePR(t, dir, d, 1, "bd", "main")
	opts := OrcaDispatchOptions{Dir: "/coord"}
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != 2 || flag(fo.starts[0], "--name") != orcaWorktreeName(f, b) {
		t.Fatalf("the stage-1 item %s starts first: %q", b, fo.starts)
	}
	writeAttempt(t, dir, b, 1, "cancelled", "cancelled", "gate")
	for i := 0; i < 3; i++ {
		if _, err := DispatchOrca(dir, opts); err != nil {
			t.Fatal(err)
		}
	}
	if len(fo.starts) != 3 {
		t.Fatalf("one restart for one cancel: %d starts", len(fo.starts))
	}
}

// A feature on Multica records the limit but shows no queue: Multica's
// dispatch starts every ready item.
func TestMaxActive_MulticaShowsNoQueue(t *testing.T) {
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	_, _ = AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if err := SetMaxActive(dir, 1); err != nil {
		t.Fatal(err)
	}
	// Published with nothing dispatched there, Orca dispatch still runs it
	// and applies the limit, so status shows the queue.
	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		f.Multica = &MulticaLink{Parent: "p"}
		return "published", nil
	}); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	s, _ := Derive(dir, f)
	if err := MarkQueued(dir, f, s); err != nil || s.MaxActive != 1 {
		t.Fatalf("published but not dispatched on Multica: the limit applies: %d %v", s.MaxActive, err)
	}
	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		f.Multica.Items = map[string]*MulticaItem{i1: {Issue: "x"}}
		return "dispatched", nil
	}); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	s, _ = Derive(dir, f)
	if err := MarkQueued(dir, f, s); err != nil {
		t.Fatal(err)
	}
	for _, is := range s.Items {
		if is.Waits != "" || s.MaxActive != 0 {
			t.Fatalf("a Multica feature shows no queue: %d %q", s.MaxActive, is.Waits)
		}
	}
}
