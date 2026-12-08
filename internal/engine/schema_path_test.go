package engine

import "testing"

func TestIsSchemaPath(t *testing.T) {
	for p, want := range map[string]bool{
		"supabase/migrations/0007_orders.sql":      true,
		"supabase/seed.sql":                        true,
		"db/migrate/20261201_add_index.rb":         true,
		"app/migrations/0003_auto.py":              true,
		"alembic/versions/4f2a_add_column.py":      true,
		"prisma/schema.prisma":                     true,
		"db/schema.rb":                             true,
		"sql/structure.sql":                        true,
		"src/Migration/AddOrders.cs":               true,
		"src/relay.py":                             false,
		"internal/feature/migrate.go":              false,
		"ui/src/components/MigrationBanner.tsx":    false,
		"docs/research/schema-design.md":           false,
		"internal/state/schema_version.go":         false,
		"agent_server/migrations_helper/readme.md": false,
	} {
		if got := IsSchemaPath(p); got != want {
			t.Errorf("IsSchemaPath(%q) = %v, want %v", p, got, want)
		}
	}
}
