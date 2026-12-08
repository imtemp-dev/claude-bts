package feature

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/orca"
)

// inOrcaAs runs the test as the Orca session named session, whichever
// session runs it; "" is outside Orca.
func inOrcaAs(t *testing.T, session string) {
	t.Helper()
	for _, v := range append(orca.Vars(), "ORCA_STRUCTURED_SESSION") {
		t.Setenv(v, "")
	}
	if session != "" {
		t.Setenv("ORCA_AGENT_SESSION_ID", session)
	}
}

// orcaFeature makes a confirmed feature of n items whose workers run in
// Orca's run_1: the i-th item's worker is ctx_<i>.
func orcaFeature(t *testing.T, n int) (dir string, items []string) {
	t.Helper()
	dir, _ = newFeature(t)
	for i := 1; i <= n; i++ {
		id, err := AddItem(dir, ItemSpec{Title: ptr("item " + itoa(i)), Type: ptr("build")})
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, id)
	}
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		f.Orca = &OrcaLink{Run: "run_1", Bound: &OrcaBound{Session: "sess-old", At: "2026-01-01T00:00:00Z"}, Items: map[string]*OrcaItem{}}
		for i, id := range items {
			f.Orca.Items[id] = &OrcaItem{Dispatch: "ctx_" + itoa(i+1), At: now()}
		}
		return "dispatched", nil
	}); err != nil {
		t.Fatal(err)
	}
	return dir, items
}

// mailRow and workerRow are rows as Orca 1.4.297 prints them.
func mailRow(id, typ, from, to, subject, body string, handled bool, dispatch string) map[string]any {
	m := map[string]any{"id": id, "type": typ, "from": from, "to": to, "handled": handled, "body": body}
	if subject != "" {
		m["subject"] = subject
	}
	if dispatch != "" {
		m["payload"] = map[string]any{"dispatchId": dispatch}
	}
	return m
}

func workerRow(dispatch, state, outcome, liveness, terminal string) map[string]any {
	w := map[string]any{"dispatchId": dispatch, "taskId": "task_" + dispatch, "state": state, "liveness": liveness, "terminal": terminal}
	if outcome != "" {
		w["outcome"] = outcome
	}
	return w
}

const notice = "Your coordinator stopped without answering your question and has no worker running for it. Decide it yourself"

func reportText(r *AttachReport) string { return strings.Join(r.Lines(), "\n") }

// A session that holds no Run is bound to the feature's, once, before the
// read-only summary; the bind is recorded as this session's; and the
// report counts the coordinator's unhandled mail by type and lists each
// item's worker.
func TestAttachOrca_BindsAnUnboundSession(t *testing.T) {
	fo := newFakeOrca(t)
	dir, items := orcaFeature(t, 2)
	inOrcaAs(t, "sess-new")
	fo.mail = []map[string]any{
		mailRow("msg_3", "worker_done", "structworker_b", "run:run_1", "done", "i2 done", false, "ctx_2"),
		mailRow("msg_2", "question", "ctx_1", "run:run_1", "Question", "scope?", false, "ctx_1"),
		mailRow("msg_1", "status", "structworker_a", "run:run_1", "progress", "read already", true, ""),
	}
	fo.workers = []map[string]any{
		workerRow("ctx_2", "succeeded", "", "exited", "structworker_b"),
		workerRow("ctx_1", "ready", "in_progress", "live", "structworker_a"),
	}
	// The session that bound the run minutes ago may still be running.
	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		f.Orca.Bound.At = now()
		return "bound", nil
	}); err != nil {
		t.Fatal(err)
	}

	rep, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	if len(fo.uses) != 1 || flag(fo.uses[0], "--id") != "run_1" {
		t.Fatalf("run-use --id run_1 once: %q", fo.uses)
	}
	if got := strings.Join(fo.calls[1], " "); !strings.HasPrefix(got, "orchestration run-use") {
		t.Fatalf("the bind comes before the reads: %q", fo.calls)
	}
	f, _ := Load(dir)
	if b := f.Orca.Bound; b == nil || b.Session != "sess-new" {
		t.Fatalf("the bind is recorded as this session's: %+v", f.Orca.Bound)
	}
	log, _ := os.ReadFile(filepath.Join(dir, ChangelogFile))
	if !strings.Contains(string(log), `"action":"attach"`) {
		t.Errorf("the bind is in the changelog:\n%s", log)
	}
	text := reportText(rep)
	for _, want := range []string{
		f.ID + ": this session is the coordinator of Orca run run_1 (bound now)",
		"Unhandled coordinator mail: 2 (question 1, worker_done 1)",
		items[0] + " worker ctx_1: live, in_progress",
		items[1] + " worker ctx_2: exited, succeeded",
		"orca orchestration check",
		"Session sess-old was bound to this run",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the report must say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "reported before an answer") {
		t.Errorf("no worker missed an answer here:\n%s", text)
	}
}

// A session that already holds the Run is not bound again, and nothing is
// written: the same report, no run-use, no new rev.
func TestAttachOrca_AlreadyBoundIsANoOp(t *testing.T) {
	fo := newFakeOrca(t)
	dir, _ := orcaFeature(t, 1)
	inOrcaAs(t, "sess-old")
	fo.current = "run_1"
	before, _ := Load(dir)

	rep, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := Load(dir)
	if len(fo.uses) != 0 || after.Rev != before.Rev {
		t.Fatalf("no bind and no write: uses %q, rev %d → %d", fo.uses, before.Rev, after.Rev)
	}
	if text := reportText(rep); !strings.Contains(text, "run_1 (already bound)") || !strings.Contains(text, "No unhandled coordinator mail") {
		t.Errorf("the report says it was bound already:\n%s", text)
	}
}

// A session that coordinates another Run is refused: binding would leave
// that Run's workers waking no one.  The refusal names the Run and its
// feature, and the way on.  With --switch (the user's word) it binds and
// names the Run it left.
func TestAttachOrca_RefusesASessionBoundToAnotherRun(t *testing.T) {
	fo := newFakeOrca(t)
	dir, _ := orcaFeature(t, 1)
	other, g, _, err := Create(CreateOptions{Title: "other work", Repo: &Repo{Key: "github.com/org/app"}, Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Mutate(other, "test", func(f *Feature) (string, error) {
		f.Orca = &OrcaLink{Run: "run_2"}
		return "dispatched", nil
	}); err != nil {
		t.Fatal(err)
	}
	inOrcaAs(t, "sess-2")
	fo.current = "run_2"
	f, _ := Load(dir)

	_, err = AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"})
	if err == nil || len(fo.uses) != 0 {
		t.Fatalf("a session bound to another run is refused: %v, uses %q", err, fo.uses)
	}
	for _, want := range []string{"run_2", g.ID, "another Orca session", "bts feature attach " + f.ID + " --switch"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal must name %q: %v", want, err)
		}
	}
	if f2, _ := Load(dir); f2.Orca.Bound.Session != "sess-old" {
		t.Errorf("a refusal records nothing: %+v", f2.Orca.Bound)
	}

	rep, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord", Switch: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(fo.uses) != 1 || rep.Left != "run_2" {
		t.Fatalf("--switch binds run_1 and leaves run_2: uses %q, %+v", fo.uses, rep)
	}
	if text := reportText(rep); !strings.Contains(text, "run_2 ("+g.ID+")") || !strings.Contains(text, "no coordinator") {
		t.Errorf("the report names the run it left and its feature:\n%s", text)
	}
}

// Without a run to bind, or outside Orca, attach refuses before asking
// Orca anything.
func TestAttachOrca_RefusesWithoutARunOrOutsideOrca(t *testing.T) {
	fo := newFakeOrca(t)
	inOrcaAs(t, "sess-1")

	dir, _ := newFeature(t)
	if _, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"}); err == nil || !strings.Contains(err.Error(), "never dispatched with --via orca") {
		t.Errorf("no run: %v", err)
	}

	if _, err := Mutate(dir, "test", func(f *Feature) (string, error) {
		f.Multica = &MulticaLink{Parent: "p", Items: map[string]*MulticaItem{"i1": {Issue: "x"}}}
		return "published", nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"}); err == nil || !strings.Contains(err.Error(), "runs on Multica") {
		t.Errorf("a Multica feature: %v", err)
	}

	dir, _ = orcaFeature(t, 1)
	inOrcaAs(t, "")
	if _, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"}); err == nil || !strings.Contains(err.Error(), "outside Orca") {
		t.Errorf("outside Orca: %v", err)
	}

	inOrcaAs(t, "sess-1")
	if err := Close(dir, "cancelled", "stop it"); err != nil {
		t.Fatal(err)
	}
	if _, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"}); err == nil || !strings.Contains(err.Error(), "is cancelled") {
		t.Errorf("a closed feature: %v", err)
	}
	if len(fo.calls) != 0 {
		t.Errorf("no refusal asks Orca anything: %q", fo.calls)
	}
}

// Orca's refusal is printed with its code and message, and bts's reading
// of it; nothing is recorded.
func TestAttachOrca_PassesOrcasRefusal(t *testing.T) {
	fo := newFakeOrca(t)
	dir, _ := orcaFeature(t, 1)
	inOrcaAs(t, "structworker_x")

	fo.useErr = map[string]string{"code": "worker_cannot_coordinate_own_run", "message": "You work Dispatch ctx_9 in Run run_1, so you cannot coordinate that Run."}
	_, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"})
	if err == nil || !strings.Contains(err.Error(), "worker_cannot_coordinate_own_run") || !strings.Contains(err.Error(), "You work Dispatch ctx_9") ||
		!strings.Contains(err.Error(), "a worker cannot coordinate") {
		t.Errorf("a worker's refusal: %v", err)
	}

	fo.useErr = map[string]string{"code": "run_not_found", "message": "Run run_1 was not found or is inspect-only."}
	_, err = AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"})
	if err == nil || !strings.Contains(err.Error(), "run_not_found") || !strings.Contains(err.Error(), "Orca no longer has run run_1") ||
		!strings.Contains(err.Error(), "bts feature item release") {
		t.Errorf("a removed run: %v", err)
	}
	if f, _ := Load(dir); f.Orca.Bound.Session != "sess-old" {
		t.Errorf("a refusal records nothing: %+v", f.Orca.Bound)
	}
}

// An item whose worker reported before its answer is named with the step
// that reaches it: Orca's "did not reach" notice, or a question that only
// Orca's notice followed (a refused reply leaves no mail).  An answered
// question, a worker the coordinator already sent a follow-up, and a live
// worker that waits on its question are not named; that waiting worker's
// "Worker stopped without reporting" escalation is counted as expected.
func TestAttachOrca_NamesAFinishedWorkerThatMissedItsAnswer(t *testing.T) {
	fo := newFakeOrca(t)
	dir, items := orcaFeature(t, 5)
	inOrcaAs(t, "sess-new")
	fo.current = "run_1"
	co := "run:run_1"
	fo.mail = []map[string]any{
		// i5's worker waits on its question: Orca escalated, it is no failure.
		mailRow("msg_15", "escalation", "structworker_e", co, "Worker stopped without reporting", "ended its turn", false, "ctx_5"),
		mailRow("msg_14", "status", co, "dispatch:ctx_5", "Re: Question", notice, false, ""),
		mailRow("msg_13", "question", "ctx_5", co, "Question", "which name?", true, "ctx_5"),
		// i4's worker missed its answer, and the coordinator sent it since:
		// a follow-up runs on its terminal.
		mailRow("msg_12", "worker_done", "structworker_d", co, "done", "decided nothing", true, "ctx_4"),
		mailRow("msg_11", "question", "ctx_4", co, "Question", "keep the flag?", true, "ctx_4"),
		// i3's question was answered.
		mailRow("msg_10", "worker_done", "structworker_c", co, "done", "used a1", true, "ctx_3"),
		mailRow("msg_9", "status", co, "dispatch:ctx_3", "Re: Question", "a1", true, ""),
		mailRow("msg_8", "status", co, "dispatch:ctx_3", "Re: Question", notice, true, ""),
		mailRow("msg_7", "question", "ctx_3", co, "Question", "q3?", true, "ctx_3"),
		// i2's reply was taken and never delivered.
		mailRow("msg_6", "escalation", "ctx_2", co, "Mail did not reach the finished worker", "Orca could not continue the worker", true, "ctx_2"),
		mailRow("msg_5", "worker_done", "structworker_b", co, "done", "no answer yet", true, "ctx_2"),
		mailRow("msg_4", "status", co, "dispatch:ctx_2", "Re: Question", "yes, both", false, ""),
		mailRow("msg_3", "question", "ctx_2", co, "Question", "both?", true, "ctx_2"),
		// i1 reported after Orca's notice; the reply was refused.
		mailRow("msg_2", "worker_done", "structworker_a", co, "done", "reported", true, "ctx_1"),
		mailRow("msg_1", "status", co, "dispatch:ctx_1", "Re: Question", notice, true, ""),
		mailRow("msg_0", "question", "ctx_1", co, "Question", "Confirm the spec: two endpoints?", true, "ctx_1"),
	}
	fo.workers = []map[string]any{
		workerRow("ctx_6", "ready", "in_progress", "live", "structworker_d"),
		workerRow("ctx_5", "ready", "in_progress", "live", "structworker_e"),
		workerRow("ctx_4", "succeeded", "", "exited", "structworker_d"),
		workerRow("ctx_3", "succeeded", "", "exited", "structworker_c"),
		workerRow("ctx_2", "succeeded", "", "exited", "structworker_b"),
		workerRow("ctx_1", "succeeded", "", "exited", "structworker_a"),
	}

	rep, err := AttachOrca(dir, AttachOrcaOptions{Dir: "/coord"})
	if err != nil {
		t.Fatal(err)
	}
	var missed []string
	for _, m := range rep.Missed {
		missed = append(missed, m.Item+"="+m.Dispatch)
	}
	if strings.Join(missed, " ") != items[0]+"=ctx_1 "+items[1]+"=ctx_2" {
		t.Fatalf("i1 and i2 missed their answers, no other: %q", missed)
	}
	text := reportText(rep)
	for _, want := range []string{
		items[0] + "'s worker reported before an answer reached it",
		"Confirm the spec: two endpoints?",
		"orca orchestration send --to dispatch:ctx_1",
		"orca orchestration send --to dispatch:ctx_2",
		"the user's answer",
		items[3] + " worker ctx_6 (follow-up of ctx_4): live, in_progress",
		"Unhandled coordinator mail: 1 (escalation 1)",
		"expected",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the report must say %q:\n%s", want, text)
		}
	}
	if rep.Expected != 1 {
		t.Errorf("the waiting worker's escalation is expected: %d", rep.Expected)
	}
}

// A dispatch from a session that holds no Run binds the feature's Run
// before it starts a worker, and records the bind.  A session that
// coordinates another Run is refused before any start.
func TestDispatchOrca_BindsBeforeStartingAWorker(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	i2, _ := AddItem(dir, ItemSpec{Title: ptr("two"), Type: ptr("build"), DependsOn: &[]string{i1}})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	opts := OrcaDispatchOptions{Dir: "/coord"}
	inOrcaAs(t, "sess-old")
	if _, err := DispatchOrca(dir, opts); err != nil {
		t.Fatal(err)
	}

	inOrcaAs(t, "sess-new")
	fo.current = ""
	writeAttempt(t, dir, i1, 1, "complete", "done", "gate")
	writePR(t, dir, i1, 1, "b1", "main")
	n := len(fo.calls)
	acts, err := DispatchOrca(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	var seq []string
	for _, c := range fo.calls[n:] {
		seq = append(seq, c[1])
	}
	if strings.Join(seq, " ") != "run-current run-use worker-start" || flag(fo.uses[0], "--id") != "run_1" {
		t.Fatalf("the bind comes before the start: %q", seq)
	}
	f, _ := Load(dir)
	if f.Orca.Bound == nil || f.Orca.Bound.Session != "sess-new" || !strings.Contains(actionText(acts), "bound this session to Orca run run_1") {
		t.Fatalf("the bind is recorded and reported: %+v\n%s", f.Orca.Bound, actionText(acts))
	}

	fo.current = "run_9"
	writeAttempt(t, dir, i2, 1, "cancelled", "cancelled", "gate")
	starts := len(fo.starts)
	if _, err := DispatchOrca(dir, opts); err == nil || !strings.Contains(err.Error(), "run_9") || !strings.Contains(err.Error(), "bts feature attach") {
		t.Fatalf("a session bound to another run is refused: %v", err)
	}
	if len(fo.starts) != starts || len(fo.uses) != 1 {
		t.Fatalf("nothing starts and nothing binds: %d starts, uses %q", len(fo.starts)-starts, fo.uses)
	}
}

// The dispatch that makes the Run records its coordinator's home (the
// project root it ran in) and the session it bound; a later dispatch from
// elsewhere keeps the home.
func TestDispatchOrca_RecordsTheCoordinatorHome(t *testing.T) {
	newFakeMultica(t)
	fo := newFakeOrca(t)
	dir, _ := newFeature(t)
	i1, _ := AddItem(dir, ItemSpec{Title: ptr("one"), Type: ptr("build")})
	if _, err := Confirm(dir, "go"); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	sub := filepath.Join(project, "cmd")
	for _, d := range []string{filepath.Join(project, ".bts"), sub} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	inOrcaAs(t, "sess-1")
	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: sub}); err != nil {
		t.Fatal(err)
	}
	f, _ := Load(dir)
	if f.Orca.Home != project || f.Orca.Bound == nil || f.Orca.Bound.Session != "sess-1" {
		t.Fatalf("the first start records the home %s and the session: %+v", project, f.Orca)
	}

	writeAttempt(t, dir, i1, 1, "cancelled", "cancelled", "gate")
	if _, err := DispatchOrca(dir, OrcaDispatchOptions{Dir: "/elsewhere"}); err != nil {
		t.Fatal(err)
	}
	f, _ = Load(dir)
	if len(fo.starts) != 2 || f.Orca.Home != project {
		t.Fatalf("a later dispatch keeps the home: %d starts, %q", len(fo.starts), f.Orca.Home)
	}
}
