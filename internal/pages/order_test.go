package pages

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// putPage writes a page record as Publish would leave it, with the stamps
// the test needs.
func putPage(t *testing.T, home, id, created, updated string) {
	t.Helper()
	p := &Page{ID: id, Title: id, Version: 1, Created: created, Updated: updated}
	if err := writeJSON(filepath.Join(home, id, "page.json"), p, 0644); err != nil {
		t.Fatal(err)
	}
}

func listIDs(t *testing.T, home string) []string {
	t.Helper()
	list, err := List(home)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range list {
		ids = append(ids, p.ID)
	}
	return ids
}

func wantOrder(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v, want %v", got, want)
		}
	}
}

// Publish stamps pages in RFC3339Nano, which drops trailing zeros, so two
// publishes in one second can carry stamps whose text order is not their
// time order. The list orders by the instant (#178). The page updated
// later was created earlier and has the later id, so only its Updated
// instant can put it first.
func TestList_OrdersByInstantNotByText(t *testing.T) {
	for _, tc := range []struct {
		name           string
		earlier, later string
	}{
		{"a trailing zero dropped", "2026-12-10T08:00:00.12345Z", "2026-12-10T08:00:00.123457Z"},
		{"a whole second", "2026-12-10T08:00:01Z", "2026-12-10T08:00:01.000001Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			putPage(t, home, "a-earlier", tc.earlier, tc.earlier)
			putPage(t, home, "z-later", "2026-12-10T07:00:00Z", tc.later)
			wantOrder(t, listIDs(t, home), "z-later", "a-earlier")
		})
	}
}

// Two pages updated at the same instant: the one created later comes first,
// then the id decides, so the order never rests on a random id suffix.
func TestList_SameUpdatedInstant(t *testing.T) {
	at := "2026-12-10T08:00:00.123456Z"
	t.Run("the later created first", func(t *testing.T) {
		home := t.TempDir()
		putPage(t, home, "a-older", "2026-12-10T07:00:00Z", at)
		putPage(t, home, "z-newer", at, at)
		wantOrder(t, listIDs(t, home), "z-newer", "a-older")
	})
	t.Run("the later created first, by instant not text", func(t *testing.T) {
		home := t.TempDir()
		putPage(t, home, "a-older", "2026-12-10T07:00:00.12345Z", at)
		putPage(t, home, "z-newer", "2026-12-10T07:00:00.123457Z", at)
		wantOrder(t, listIDs(t, home), "z-newer", "a-older")
	})
	t.Run("then by id", func(t *testing.T) {
		home := t.TempDir()
		putPage(t, home, "page-zzzz", at, at)
		putPage(t, home, "page-aaaa", at, at)
		wantOrder(t, listIDs(t, home), "page-aaaa", "page-zzzz")
		// The directory listing is already in name order, so compare
		// directly as well.
		a, z := &Page{ID: "page-aaaa", Created: at, Updated: at}, &Page{ID: "page-zzzz", Created: at, Updated: at}
		if newerFirst(z, a) <= 0 || newerFirst(a, z) >= 0 {
			t.Errorf("same stamps must order by id: newerFirst(z, a) = %d, newerFirst(a, z) = %d", newerFirst(z, a), newerFirst(a, z))
		}
	})
	t.Run("a stamp that does not parse counts as the oldest", func(t *testing.T) {
		home := t.TempDir()
		putPage(t, home, "garbled-aaaa", "yesterday", "yesterday")
		putPage(t, home, "dated-zzzz", "2026-12-10T08:00:00Z", "2026-12-10T08:00:00Z")
		wantOrder(t, listIDs(t, home), "dated-zzzz", "garbled-aaaa")
	})
}

// Review pages order the most recently changed first; pages changed at the
// same instant order by key, not by where the glob found them.
func TestProjectReviews_OrdersByModTimeThenKey(t *testing.T) {
	recipe := filepath.Join("recipes", "r-0001", "review", "page.html")
	feature := filepath.Join("features", "login", "review", "page.html")
	at := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                string
		recipeAt, featureAt time.Time
		want                []string
	}{
		{"the later changed first", at.Add(time.Second), at, []string{"r-0001", "feature:login"}},
		{"the same instant by key", at, at, []string{"feature:login", "r-0001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for rel, mod := range map[string]time.Time{recipe: tc.recipeAt, feature: tc.featureAt} {
				p := writeFile(t, filepath.Join(root, ".bts", "local", rel), "<title>x</title>")
				if err := os.Chtimes(p, mod, mod); err != nil {
					t.Fatal(err)
				}
			}
			var keys []string
			for _, e := range ProjectReviews(root, nil) {
				keys = append(keys, e.Key)
			}
			wantOrder(t, keys, tc.want...)
		})
	}
}
