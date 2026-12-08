package template

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// bts #38: bts's verifier declared `name: verifier`, and so did the host
// project's own verifier agent.  Claude Code loads one of two agents with
// the same name and does not say which, so /bts-verify ran in whichever
// one a session happened to load.  Every bts agent's name carries the
// prefix its file already has.
func TestAgentTemplates_NameIsTheFileName(t *testing.T) {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(fsys, ".claude/agents/*.md")
	if err != nil || len(files) == 0 {
		t.Fatalf("no agent templates found: %v", err)
	}
	for _, p := range files {
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSuffix(path.Base(p), ".md")
		if got := frontmatterName(data); got != want {
			t.Errorf("%s declares name %q, want %q", p, got, want)
		}
	}
}

// agentRefRes find where a skill or rule names an agent: a fork's
// `agent:` frontmatter, an Agent call's subagent_type, the Agent(name)
// shorthand, and prose that calls a backticked name an agent.
var agentRefRes = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^agent:\s*([a-z][a-z0-9-]+)\s*$`),
	regexp.MustCompile(`subagent_type:\s*"([a-z][a-z0-9-]+)"`),
	regexp.MustCompile(`Agent\(([a-z][a-z0-9-]+)\)`),
	regexp.MustCompile("`([a-z][a-z0-9-]+)` agents?\\b"),
}

// builtinAgents are Claude Code's own agents, which a skill may name.
var builtinAgents = map[string]bool{"general-purpose": true}

// Every name a skill or rule gives an agent is one bts ships, so a renamed
// agent cannot leave a step spawning a name nothing declares, or one a
// host project's agent declares.
func TestTemplates_AgentReferencesNameAShippedAgent(t *testing.T) {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		t.Fatal(err)
	}
	shipped := AgentNames()
	if len(shipped) == 0 {
		t.Fatal("no agent names read from the templates")
	}
	refs := 0
	err = fs.WalkDir(fsys, ".claude", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") || strings.HasPrefix(p, ".claude/agents/") {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		for _, re := range agentRefRes {
			for _, m := range re.FindAllStringSubmatch(string(data), -1) {
				refs++
				if _, ok := shipped[m[1]]; !ok && !builtinAgents[m[1]] {
					t.Errorf("%s names agent %q, which no bts agent declares", p, m[1])
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if refs < 20 {
		t.Fatalf("found only %d agent references; the patterns no longer match the skills", refs)
	}
}

func putFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func agentFile(name string) string {
	return "---\nname: " + name + "\ndescription: x\n---\n\nbody\n"
}

func TestAgentNameClashes(t *testing.T) {
	root := t.TempDir()
	putFile(t, root, ".claude/agents/bts-verifier.md", agentFile("bts-verifier"))
	putFile(t, root, ".claude/agents/bts-auditor.md", agentFile("bts-auditor"))
	putFile(t, root, ".claude/agents/verifier.md", agentFile("verifier")) // the host's own: no clash now
	if got := AgentNameClashes(root); len(got) != 0 {
		t.Fatalf("no project agent declares a bts name: %v", got)
	}

	putFile(t, root, ".claude/agents/review/checker.md", "---\nname: \"bts-verifier\"\n---\n")
	putFile(t, root, ".claude/agents/audit.md", agentFile("bts-auditor"))
	got := AgentNameClashes(root)
	if len(got) != 2 {
		t.Fatalf("want the two clashing files, got %v", got)
	}
	joined := got[0].String() + "\n" + got[1].String()
	for _, want := range []string{".claude/agents/review/checker.md", ".claude/agents/audit.md", "bts-verifier", "bts-auditor", ".claude/agents/bts-verifier.md"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the clashes must name %s: %s", want, joined)
		}
	}

	// A project whose bts agents still carry the old names clashes with
	// the host's verifier until `bts update` renames them.
	old := t.TempDir()
	putFile(t, old, ".claude/agents/bts-verifier.md", agentFile("verifier"))
	putFile(t, old, ".claude/agents/verifier.md", agentFile("verifier"))
	got = AgentNameClashes(old)
	if len(got) != 1 || !strings.Contains(got[0].String(), "bts update") {
		t.Fatalf("an old bts name clashes too, and bts update is the fix: %v", got)
	}
}

// Claude Code keeps an agent's `memory: local` under its name, so the
// reviewers' memory moves with the rename.
func TestMigrateAgentMemory(t *testing.T) {
	root := t.TempDir()
	mem := ".claude/agent-memory-local/"
	// Renamed, with memory under the old name: moves.
	putFile(t, root, ".claude/agents/bts-reviewer-quality.md", agentFile("bts-reviewer-quality"))
	putFile(t, root, mem+"reviewer-quality/MEMORY.md", "learned")
	// Both directories exist: both stay, and the note says so.
	putFile(t, root, ".claude/agents/bts-reviewer-arch.md", agentFile("bts-reviewer-arch"))
	putFile(t, root, mem+"reviewer-arch/MEMORY.md", "old")
	putFile(t, root, mem+"bts-reviewer-arch/MEMORY.md", "new")
	// A host agent declares the old name: the directory is the host's.
	putFile(t, root, ".claude/agents/bts-reviewer-security.md", agentFile("bts-reviewer-security"))
	putFile(t, root, ".claude/agents/team/sec.md", agentFile("reviewer-security"))
	putFile(t, root, mem+"reviewer-security/MEMORY.md", "host's")
	// bts's agent still has the old name (a recipe held the update): the
	// directory is still in use under it.
	putFile(t, root, ".claude/agents/bts-diagnosis-validator.md", agentFile("diagnosis-validator"))
	putFile(t, root, mem+"diagnosis-validator/MEMORY.md", "in use")

	var warnings []string
	note := migrateAgentMemory(root, &warnings)
	if len(warnings) != 0 || !strings.Contains(note, "1") || !strings.Contains(note, "reviewer-arch") {
		t.Fatalf("one move, and the split reviewer-arch named: %q %v", note, warnings)
	}
	if data, err := os.ReadFile(filepath.Join(root, mem, "bts-reviewer-quality", "MEMORY.md")); err != nil || string(data) != "learned" {
		t.Errorf("reviewer-quality's memory must move to bts-reviewer-quality: %q %v", data, err)
	}
	for _, stays := range []string{"reviewer-arch", "bts-reviewer-arch", "reviewer-security", "diagnosis-validator"} {
		if _, err := os.Stat(filepath.Join(root, mem, stays, "MEMORY.md")); err != nil {
			t.Errorf("%s must stay: %v", stays, err)
		}
	}
	for _, absent := range []string{"reviewer-quality", "bts-reviewer-security", "bts-diagnosis-validator"} {
		if _, err := os.Stat(filepath.Join(root, mem, absent)); !os.IsNotExist(err) {
			t.Errorf("%s must not exist (err=%v)", absent, err)
		}
	}
	if again := migrateAgentMemory(root, &warnings); strings.Contains(again, "Moved") {
		t.Errorf("a second run moves nothing: %q", again)
	}
	if note := migrateAgentMemory(t.TempDir(), &warnings); note != "" {
		t.Errorf("a project with no agent memory gives no note: %q", note)
	}
}

// The update that renames bts's agents says so, once.
func TestUpdate_NotesTheAgentRename(t *testing.T) {
	root := updateRoot(t, "v-old")
	putFile(t, root, ".claude/agents/bts-verifier.md", agentFile("verifier"))
	res, err := Update(root, "v-new")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "bts-verifier") {
		t.Fatalf("the deploy that renames the agents must say so: %v", res.Notes)
	}
	res, err = Update(root, "v-new")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(res.Notes, "\n"), "bts-verifier") {
		t.Fatalf("the rename note comes once: %v", res.Notes)
	}
}

// A clash reaches `bts update` and the SessionStart hook as a warning.
func TestUpdate_WarnsOfAnAgentNameClash(t *testing.T) {
	root := updateRoot(t, "v-current")
	putFile(t, root, ".claude/agents/bts-verifier.md", agentFile("bts-verifier"))
	putFile(t, root, ".claude/agents/checker.md", agentFile("bts-verifier"))
	res := CleanupOnly(root)
	if !strings.Contains(strings.Join(res.Warnings, "\n"), ".claude/agents/checker.md") {
		t.Fatalf("the clash must be a warning: %v", res.Warnings)
	}
}
