package template

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// excludeMarker opens the block EnsureExclude writes.  It is the comment the
// maintainer's own Carepatron-App checkout already carries, so a repository
// set up by hand is recognised and left alone.
const excludeMarker = "# claude-bts (bts) project files: kept out of git in every worktree of this repo"

// excludePatterns keep every file `bts init --exclude` writes out of git.  The
// first seven are the hand-written block; settings.local.json is where the
// hooks are registered, and a repository that does not already ignore it
// would otherwise show it as untracked.
var excludePatterns = []string{
	"/.bts/",
	"/.claude/agents/bts-*",
	"/.claude/hooks/bts-*",
	"/.claude/rules/bts-*",
	"/.claude/skills/bts-*/",
	"/.claude/commands/bts-*",
	"/.verify/",
	"/.claude/settings.local.json",
}

// ExcludePath returns the info/exclude file git reads for the repository at
// root.  For a linked worktree it is the shared one in the common git
// directory, so one block covers every worktree of that clone, including a
// Multica task's worktree, whose clone is the daemon's bare cache.
func ExcludePath(root string) (string, error) {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude").Output()
	if err != nil {
		return "", fmt.Errorf("%s is not inside a git repository", root)
	}
	return strings.TrimSpace(string(out)), nil
}

// EnsureExclude keeps bts's files out of git for the repository at root
// without touching a tracked file: it appends the bts block to the
// repository's info/exclude unless the block, or a "/.bts/" rule, is there.
// It reports whether it wrote anything.
//
// It runs before EnsureGitignore, which then finds .bts/local/ already
// ignored and leaves .gitignore alone (gitIgnoresLocal).
func EnsureExclude(root string) (bool, error) {
	path, err := ExcludePath(root)
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	existing := string(data)
	for _, line := range strings.Split(existing, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == excludeMarker || line == "/.bts/" {
			return false, nil
		}
	}

	var b strings.Builder
	b.WriteString(existing)
	if existing != "" {
		if !strings.HasSuffix(existing, "\n") {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString(excludeMarker)
	b.WriteByte('\n')
	for _, p := range excludePatterns {
		b.WriteString(p)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, []byte(b.String()), 0644); err != nil {
		return false, err
	}
	return true, nil
}

// excludeModeSkips are template paths `bts init --exclude` does not deploy.
// Both are conveniences for a repository that adopts bts (Context7 for the
// research skills, Markdown snippets for VS Code); in a product repository
// bts only visits, each would be a new file at the repository root.
var excludeModeSkips = []string{".mcp.json", ".vscode/"}

// InExcludeMode reports whether the repository at root keeps bts out of git
// through info/exclude (`bts init --exclude`): the block EnsureExclude
// writes, or a "/.bts/" rule, is there.
func InExcludeMode(root string) bool {
	path, err := ExcludePath(root)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == excludeMarker || line == "/.bts/" {
			return true
		}
	}
	return false
}

// templateFiles lists the embedded template files keep accepts, as
// slash paths.
func templateFiles(keep func(path string) bool) []string {
	tmplFS, err := EmbeddedTemplates()
	if err != nil {
		return nil
	}
	var out []string
	_ = fs.WalkDir(tmplFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || isRuntimeState(path) {
			return nil
		}
		if keep(path) {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// ForceWrittenOutside lists the files an update overwrites outside .bts/
// and .claude/: bts's own churn there, which feature pr does not count as
// an item's uncommitted work (bts #159).  User-owned files an update never
// overwrites (.mcp.json, .gitignore) are not listed.
func ForceWrittenOutside() []string {
	skip := map[string]bool{}
	for _, f := range updateSkipFiles {
		skip[f] = true
	}
	return templateFiles(func(path string) bool {
		return !skip[path] && !strings.HasPrefix(path, ".bts/") && !strings.HasPrefix(path, ".claude/")
	})
}

// SkipInExcludeMode reports whether `bts init --exclude` leaves a template
// path out.
func SkipInExcludeMode(path string) bool {
	for _, s := range excludeModeSkips {
		if path == s || (strings.HasSuffix(s, "/") && strings.HasPrefix(path+"/", s)) {
			return true
		}
	}
	return false
}
