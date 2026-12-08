package engine

import (
	"path"
	"path/filepath"
	"strings"
)

// IsSchemaPath reports whether a path looks like a database migration or
// schema file: a file a test command may apply to a database outside the
// copy bts runs it in, such as a local stack every worktree shares (bts
// #78).  It only decides a warning, so it leans to saying yes.
func IsSchemaPath(p string) bool {
	p = filepath.ToSlash(p)
	for _, seg := range strings.Split(path.Dir(p), "/") {
		switch strings.ToLower(seg) {
		case "migrations", "migration", "migrate", "alembic", "supabase":
			return true
		}
	}
	base := strings.ToLower(path.Base(p))
	return strings.HasSuffix(base, ".sql") || strings.HasSuffix(base, ".prisma") || base == "schema.rb"
}
