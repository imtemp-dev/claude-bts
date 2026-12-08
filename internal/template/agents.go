package template

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// bts's agents are named after their files, `bts-<role>` (bts #38).  Claude
// Code knows an agent only by the `name:` in its frontmatter, and of two
// files under `.claude/agents/` that declare the same name it loads one and
// does not say which.  bts's verifier was `name: verifier`, as was a host
// project's own verifier agent, so /bts-verify ran in whichever one a
// session happened to load.

// agentNameRe reads the name line of a frontmatter block.
var agentNameRe = regexp.MustCompile(`(?m)^name:[ \t]*["']?([^"'\s#]+)["']?[ \t]*(?:#.*)?$`)

// frontmatterName is the `name:` of a markdown file's YAML frontmatter, or
// "" when it has none.
func frontmatterName(data []byte) string {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return ""
	}
	end := strings.Index(s[4:], "\n---")
	if end < 0 {
		return ""
	}
	if m := agentNameRe.FindStringSubmatch(s[4 : 4+end+1]); m != nil {
		return m[1]
	}
	return ""
}

// AgentNames maps the name of each agent bts ships to its file, relative to
// the project root (bts-verifier → .claude/agents/bts-verifier.md).
func AgentNames() map[string]string {
	fsys, err := EmbeddedTemplates()
	if err != nil {
		return nil
	}
	files, err := fs.Glob(fsys, ".claude/agents/*.md")
	if err != nil {
		return nil
	}
	names := map[string]string{}
	for _, p := range files {
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			continue
		}
		if n := frontmatterName(data); n != "" {
			names[n] = p
		}
	}
	return names
}

// AgentNameClash is a project agent file that declares a name one of bts's
// agents uses.
type AgentNameClash struct {
	Path    string // the project's file, relative to the root
	Name    string // the name both declare
	BtsPath string // bts's file
	Renamed string // the name bts update gives bts's agent, when it has the old one still
}

func (c AgentNameClash) String() string {
	fix := "rename the project's agent"
	if c.Renamed != "" {
		fix = fmt.Sprintf("`bts update` renames bts's agent to %s", c.Renamed)
	}
	return fmt.Sprintf("%s declares `name: %s`, which bts's %s uses; Claude Code loads only one of two agents with the same name, "+
		"so a bts step may run in the project's agent instead: %s (bts #38)", c.Path, c.Name, c.BtsPath, fix)
}

// projectAgentNames reads the name of every agent file under the project's
// .claude/agents/, at any depth, as Claude Code scans it: relative path →
// name.
func projectAgentNames(root string) map[string]string {
	dir := filepath.Join(root, ".claude", "agents")
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		if n := frontmatterName(data); n != "" {
			out[filepath.ToSlash(rel)] = n
		}
		return nil
	})
	return out
}

// AgentNameClashes lists the project's agent files, other than bts's own,
// that declare a name a bts agent uses: the name bts's file in the project
// declares, which before `bts update` may still be its old one.  Only the
// project's .claude/agents/ counts; a user-level agent of the same name
// loses to the project's.
func AgentNameClashes(root string) []AgentNameClash {
	project := projectAgentNames(root)
	bts := map[string]string{}     // name bts's agent has in the project → its file
	renamed := map[string]string{} // an old name → the name bts update gives it
	for name, p := range AgentNames() {
		has := project[p]
		if has == "" {
			has = name
		}
		bts[has] = p
		if has != name {
			renamed[has] = name
		}
	}
	btsFile := map[string]bool{}
	for _, p := range bts {
		btsFile[p] = true
	}
	var out []AgentNameClash
	for p, name := range project {
		if btsFile[p] {
			continue
		}
		if own, ok := bts[name]; ok {
			out = append(out, AgentNameClash{Path: p, Name: name, BtsPath: own, Renamed: renamed[name]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// renamedAgents maps each bts agent's name before bts #38 to its name now
// (verifier → bts-verifier).
func renamedAgents() map[string]string {
	out := map[string]string{}
	for name := range AgentNames() {
		if old := strings.TrimPrefix(name, "bts-"); old != name {
			out[old] = name
		}
	}
	return out
}

// migrateAgentMemory moves what Claude Code remembered for a bts agent
// under its old name, `.claude/agent-memory-local/<role>/` (`memory:
// local` is kept by agent name), to the directory its new name uses, so
// the reviewers keep what they learned across the rename.  It moves only
// once bts's agent file in the project has the new name: while a recipe
// holds the update, the old agent still writes under the old name.  A
// directory a project agent's name also claims is the project's, and
// stays; so does one whose new directory exists already, which the note
// names.
func migrateAgentMemory(root string, warnings *[]string) string {
	memDir := filepath.Join(root, ".claude", "agent-memory-local")
	if _, err := os.Stat(memDir); err != nil {
		return ""
	}
	project := projectAgentNames(root)
	btsFile := map[string]bool{}
	for _, p := range AgentNames() {
		btsFile[p] = true
	}
	owned := map[string]bool{} // names a project agent other than bts's declares
	for p, name := range project {
		if !btsFile[p] {
			owned[name] = true
		}
	}
	moved := 0
	var split []string
	for old, name := range renamedAgents() {
		from := filepath.Join(memDir, old)
		if fi, err := os.Stat(from); err != nil || !fi.IsDir() {
			continue
		}
		if project[path.Join(".claude/agents", name+".md")] != name || owned[old] {
			continue
		}
		to := filepath.Join(memDir, name)
		if _, err := os.Stat(to); err == nil {
			split = append(split, old)
			continue
		}
		if err := os.Rename(from, to); err != nil {
			*warnings = append(*warnings, fmt.Sprintf("move agent memory %s to %s: %v", old, name, err))
			continue
		}
		moved++
	}
	sort.Strings(split)
	var notes []string
	if moved > 0 {
		notes = append(notes, fmt.Sprintf("Moved %d bts agent memory folder(s) in .claude/agent-memory-local/ to the agents' bts- names", moved))
	}
	if len(split) > 0 {
		notes = append(notes, fmt.Sprintf(".claude/agent-memory-local/ holds both the old and the bts- folder for %s; "+
			"the agents read only the bts- one, so merge the old one into it and delete it", strings.Join(split, ", ")))
	}
	return strings.Join(notes, "\n")
}

// deployedAgentNames is the name each of bts's agent files in the project
// declares now, by file.
func deployedAgentNames(root string) map[string]string {
	out := map[string]string{}
	for _, p := range AgentNames() {
		if n := agentFileName(root, p); n != "" {
			out[p] = n
		}
	}
	return out
}

// agentRenameNote says the deploy just renamed bts's agents, given the
// names their files had before it (deployedAgentNames): once, on the
// deploy that did.
func agentRenameNote(root string, before map[string]string) string {
	for name, p := range AgentNames() {
		old := before[p]
		if old != "" && old != name && agentFileName(root, p) == name {
			return "bts's agents are now named after their files, bts-<role> (bts #38): /bts-verify runs as bts-verifier, " +
				"/bts-review spawns bts-reviewer-quality, and so on, so a project agent of the old name no longer takes their place. " +
				"Claude Code picks the new names up without a restart, except for a .claude/ added with --add-dir."
		}
	}
	return ""
}

// agentFileName is the name one agent file in the project declares.
func agentFileName(root, rel string) string {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	return frontmatterName(data)
}
