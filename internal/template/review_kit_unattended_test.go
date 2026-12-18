package template

import (
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

const kitJS = ".claude/skills/bts-review-page/kit/bts-review-kit.js"

func readKit(t *testing.T, p string) string {
	t.Helper()
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(fsys, p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// unattendedRegion is the kit's pure rule for a round no session has seen,
// between its marker comments.
func unattendedRegion(t *testing.T, kit string) string {
	t.Helper()
	const begin, end = "/* bts:unattended begin */", "/* bts:unattended end */"
	i, j := strings.Index(kit, begin), strings.Index(kit, end)
	if i < 0 || j < i {
		t.Fatalf("the kit has no %s … %s region", begin, end)
	}
	return kit[i+len(begin) : j]
}

// bts #208: the owner pressed Confirm on a local page while no session ran
// `bts review wait`, and the page said "Sent. Waiting for Claude." in the
// applied green for three hours.  A round is unattended while it is still
// submitted, was sent with no session waiting, and none waits now; the
// waiting flag alone would flag every healthy round, since `bts review
// wait` clears it as soon as it sees one.
func TestReviewKit_UnattendedRule(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	script := unattendedRegion(t, readKit(t, kitJS)) + `
const cases = [
  [{ status: 'submitted', unattended: true }, 'no_session', true],
  [{ status: 'submitted', unattended: true }, 'available', false],  // a session waits now
  [{ status: 'submitted', unattended: true }, 'off', false],        // the server is down, not "no session"
  [{ status: 'submitted', unattended: false }, 'no_session', false], // sent while one waited: wait cleared the flag
  [{ status: 'submitted' }, 'no_session', false],                    // a round from an older kit
  [{ status: 'picked', unattended: true }, 'no_session', false],
  [{ status: 'processed', unattended: true }, 'no_session', false],
  [null, 'no_session', false],
];
let bad = 0;
for (const [r, can, want] of cases) {
  if (unattended(r, can) !== want) { bad++; console.log('unattended(' + JSON.stringify(r) + ', ' + can + ') != ' + want); }
}
// A round sent while no session waits goes unseen, unless a session is
// working on a round it took: it waits again once it answers.
const sent = [
  ['no_session', [], true],
  ['no_session', [{ status: 'processed' }], true],
  ['no_session', [{ status: 'processed' }, { status: 'picked' }], false],
  ['available', [], false],
  ['unknown', [], false],
  ['off', [], false],
];
for (const [can, rounds, want] of sent) {
  if (sentUnattended(can, rounds) !== want) { bad++; console.log('sentUnattended(' + can + ', ' + JSON.stringify(rounds) + ') != ' + want); }
}
// bts #208: the server's verdict decides when it sends one.  A round left
// picked by a session that stopped no longer silences the warning.
const verdict = [
  ['no_session', [{ status: 'picked' }], 'none', true],
  ['available', [{ status: 'picked' }], 'working', false],
  ['available', [], 'waiting', false],
  ['off', [], 'none', false],
];
for (const [can, rounds, attention, want] of verdict) {
  if (sentUnattended(can, rounds, attention) !== want) { bad++; console.log('sentUnattended(' + can + ', ' + JSON.stringify(rounds) + ', ' + attention + ') != ' + want); }
}
globalThis.ago = () => '3 min';
if (!takenLabel({ round: 1, picked: 't' }, new Set([1])).includes('the session that took it has stopped')) { bad++; console.log('a stalled round does not say its session stopped'); }
if (takenLabel({ round: 1, picked: 't' }, new Set([2])) !== 'Claude is working on it, picked up 3 min ago') { bad++; console.log('a round being answered says so'); }
// A note marked sent on a local page whose round was never written was not
// sent; it goes out again with the next send.
const have = new Map([['r-1', { status: 'submitted' }]]);
const str = [
  [{ status: 'submitted', round: 2 }, true, true],
  [{ status: 'submitted', round: 1 }, true, false],
  [{ status: 'submitted', round: 2 }, false, false], // a claude.ai page's rounds are not all on the page
  [{ status: 'draft', round: null }, true, false],
  [{ status: 'answered', round: 2 }, true, false],
];
for (const [n, local, want] of str) {
  if (stranded(n, have, local) !== want) { bad++; console.log('stranded(' + JSON.stringify(n) + ', ' + local + ') != ' + want); }
}
if (typeof UNSEEN !== 'string' || !UNSEEN.includes('bts review import')) { bad++; console.log('UNSEEN does not name the command'); }
process.exit(bad ? 1 : 0);
`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Every round the page sends records whether a session was waiting, and
// every place that says a sent round is on its way asks the rule first.
func TestReviewKit_EverySurfaceAsksTheRule(t *testing.T) {
	kit := readKit(t, kitJS)
	if n := strings.Count(kit, "store.round("); n != strings.Count(kit, "unattended: ") || n < 3 {
		t.Errorf("each of the %d round writes must record unattended (found %d)", n, strings.Count(kit, "unattended: "))
	}
	for _, want := range []string{
		// The progress chip and the tray headers, and the chip's colour.
		"if (unattended(r, S.can)) return 'sent '",
		"chip.dataset.state = unattended(last, S.can)",
		// The confirm row, out of the applied green.
		"row.classList.toggle('btsr-unattended', unseen || lost)",
		// A sent note's own text.
		"'Sent. ' + UNSEEN",
		// Confirm pressed while a round sits unseen.
		"is still on this page: no Claude session has seen it",
		// Before the user sends.
		"No Claude session is waiting: your confirmation is kept on this page",
		// A stranded note goes back to Ready to send; a stranded
		// confirmation asks to be sent again.
		"n.status === 'draft' || (isStranded(n) && n.kind !== 'confirm')",
		"Not sent: the review server did not take it. Confirm again.",
		// A round this page just wrote is not stranded before the state
		// showing it arrives, or a second Send would resend its notes.
		"!S.wrote.has('r-' + n.round) && stranded(",
		"S.wrote.add(id)",
	} {
		if !strings.Contains(kit, want) {
			t.Errorf("the kit lacks %q", want)
		}
	}
	css := readKit(t, ".claude/skills/bts-review-page/kit/bts-review-kit.css")
	if !strings.Contains(css, ".btsr-crow.btsr-unattended") || !strings.Contains(css, `.btsr-chip[data-state="unattended"]`) {
		t.Error("the css must style an unattended round apart from the applied green")
	}
}
