package feature

import (
	"strings"
	"testing"
)

// bts #232 item 2: a worker bts started that never claimed its item held
// a slot for up to 30 minutes, and past that a planned item was never
// started again; item release refused, as there was no attempt.  The
// user's release of the start frees the slot and lets the next dispatch
// start a new worker.

func twoItemsOneSlot(t *testing.T) (*fakeOrca, string, string, string, OrcaDispatchOptions) {
	t.Helper()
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
	return fo, dir, i1, i2, opts
}

func TestReleaseWorker_FreesAnUnclaimedStartWithinTheGrace(t *testing.T) {
	fo, dir, i1, i2, opts := twoItemsOneSlot(t)
	if len(fo.starts) != 1 {
		t.Fatalf("one slot, one start: %d", len(fo.starts))
	}
	r, err := ReleaseWorker(dir, i1, "its worker hung on a prompt")
	if err != nil || r.Dispatch != "ctx_1" || r.Attempt != 0 {
		t.Fatalf("the start is released: %+v %v", r, err)
	}
	acts, err := DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	oi := f.Orca.Items[i1]
	if len(fo.starts) != 2 || oi.Dispatch != "ctx_2" || oi.Starts != 2 || oi.Released != nil {
		t.Fatalf("the next dispatch restarts i1 at once, the release gone with the new start: %d starts %+v\n%s", len(fo.starts), oi, actionText(acts))
	}
	if !strings.Contains(actionText(acts), i2+": queued") {
		t.Errorf("i2 still waits: i1's new worker holds the slot:\n%s", actionText(acts))
	}
}

func TestReleaseWorker_RestartsAPlannedItemPastTheGrace(t *testing.T) {
	fo, dir, i1, _, opts := twoItemsOneSlot(t)
	agePending(t, dir, i1)
	acts, err := DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if text := actionText(acts); !strings.Contains(text, "bts feature item release") || !strings.Contains(text, "worker-stop --dispatch ctx_1") {
		t.Errorf("the note names the stop and the release:\n%s", text)
	}
	// Past the grace i1 held no slot, so i2 took it.
	starts := len(fo.starts)
	if _, err := ReleaseWorker(dir, i1, "it never started"); err != nil {
		t.Fatal(err)
	}
	acts, err = DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(actionText(acts), i1+": queued") || len(fo.starts) != starts {
		t.Fatalf("the released item waits for a slot like any other: %d starts\n%s", len(fo.starts), actionText(acts))
	}
	if err := SetMaxActive(dir, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != starts+1 || f.Orca.Items[i1].Dispatch != "ctx_"+itoa(starts+1) {
		t.Fatalf("a released planned item is started again: %d starts %+v", len(fo.starts), f.Orca.Items[i1])
	}
}

// The released worker claims after all, before the next dispatch: the
// item is its, and no new worker starts.
func TestReleaseWorker_AClaimAfterTheReleaseWins(t *testing.T) {
	fo, dir, i1, _, opts := twoItemsOneSlot(t)
	if _, err := ReleaseWorker(dir, i1, "looked stuck"); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, i1, 1, "", "", "")
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if len(fo.starts) != 1 || f.Orca.Items[i1].Dispatch != "ctx_1" {
		t.Fatalf("the worker that claimed keeps the item: %d starts %+v", len(fo.starts), f.Orca.Items[i1])
	}
	s, _ := Derive(dir, f)
	if held := inFlight(f, s); len(held) != 1 || held[0] != i1 {
		t.Errorf("its open attempt holds the slot: %v", held)
	}
}

// A stacked item's released worker that claims after all is still asked
// to restack when the item under it merges, and the run summary shows it
// as the item's worker, not a released one.
func TestReleaseWorker_ALateClaimIsTreatedAsTheItemsWorker(t *testing.T) {
	fm := newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	u1 := writePR(t, dir, i1, 1, "b1", "main")
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	worker := f.Orca.Items[i2].Dispatch
	if _, err := ReleaseWorker(dir, i2, "looked stuck"); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if rs := summarize(f, "run_1", nil, nil); !workerReleased(rs, i2) {
		t.Errorf("before a claim the summary marks the start released: %+v", rs.Workers)
	}
	// The worker claims after all, finishes and opens its pull request.
	writeAttempt(t, dir, i2, 1, "complete", "done", "gate")
	writePR(t, dir, i2, 1, "b2", "b1")
	f, _ = Load(dir)
	if rs := summarize(f, "run_1", nil, nil); workerReleased(rs, i2) {
		t.Errorf("after its claim the worker is the item's, not released: %+v", rs.Workers)
	}
	fm.prStates[u1] = "MERGED"
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}
	if len(fo.sends) != 1 || flag(fo.sends[0], "--to") != "dispatch:"+worker {
		t.Fatalf("the worker that claimed is asked to restack: %q", fo.sends)
	}
}

func workerReleased(rs RunSummary, item string) bool {
	for _, w := range rs.Workers {
		if w.Item == item {
			return w.Released
		}
	}
	return false
}

func TestReleaseWorker_Refusals(t *testing.T) {
	_, dir, i1, i2, _ := twoItemsOneSlot(t)
	if _, err := ReleaseWorker(dir, i1, " "); err == nil {
		t.Error("the user's words are required")
	}
	if _, err := ReleaseWorker(dir, i2, "x"); err == nil || !strings.Contains(err.Error(), "nothing to release") {
		t.Errorf("an item with no start and no attempt has nothing to release: %v", err)
	}
	if err := DecideItem(dir, i1, "skip", "not now"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReleaseWorker(dir, i1, "x"); err == nil || !strings.Contains(err.Error(), "is skip") {
		t.Errorf("a skipped item's start is not released: %v", err)
	}
	if err := RestoreItem(dir, i1, "back"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReleaseWorker(dir, i1, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReleaseWorker(dir, i1, "x"); err == nil || !strings.Contains(err.Error(), "already released") {
		t.Errorf("a second release is refused: %v", err)
	}
	// An open attempt still takes the attempt's release.
	writeAttempt(t, dir, i1, 1, "", "", "")
	if r, err := ReleaseWorker(dir, i1, "the run died"); err != nil || r.Attempt != 1 || r.Dispatch != "" {
		t.Errorf("an open attempt is released as before: %+v %v", r, err)
	}
}
