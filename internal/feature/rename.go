package feature

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Rename gives a draft feature a new slug (bts #135): its id, its directory
// and its .ids entry change together, and its number stays.  The id is
// written outside feature.json once the feature leaves the draft (a
// confirmation's snapshot, the recipes that claim its items, Multica and
// Orca, other features' after refs), so only a draft that nothing outside
// the store names can move.  The same slug again is no change.
func Rename(dir, slug string) (string, *Feature, error) {
	if why := ValidSlug(slug); why != "" {
		return "", nil, fmt.Errorf("--slug: %s", why)
	}
	unlock, err := lockFor(dir, lockTimeout)
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	f, err := Load(dir)
	if err != nil {
		return "", nil, err
	}
	if f.Schema > Schema {
		return "", nil, fmt.Errorf("%s was written by a newer bts (schema %d, this build knows %d); upgrade bts before changing it", FeatureFile, f.Schema, Schema)
	}
	num := idPrefix.FindString(f.ID)
	if num == "" {
		return "", nil, fmt.Errorf("feature id %q has no f-NNN number", f.ID)
	}
	newID := num + "-" + slug
	if newID == f.ID {
		return dir, f, nil
	}
	if why := renameBlocked(f); why != "" {
		return "", nil, fmt.Errorf("feature %s keeps its id: %s", f.ID, why)
	}
	newDir := filepath.Join(filepath.Dir(dir), newID)
	if _, err := os.Lstat(newDir); err == nil {
		return "", nil, fmt.Errorf("%s is already there; choose another slug", newDir)
	} else if !os.IsNotExist(err) {
		return "", nil, err
	}
	store, err := StoreRoot()
	if err != nil {
		return "", nil, err
	}
	entry := filepath.Join(idsDir(store), num, "dir")
	oldEntry, err := os.ReadFile(entry)
	if err != nil {
		return "", nil, fmt.Errorf("feature %s has no entry in %s: %v", f.ID, idsDir(store), err)
	}
	if err := os.Rename(dir, newDir); err != nil {
		return "", nil, err
	}
	// Relative to the store when it is inside it, as allocate writes it.
	p := newDir
	if rel, err := filepath.Rel(store, newDir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		p = rel
	}
	if err := writeAtomic(entry, []byte(filepath.ToSlash(p)+"\n")); err != nil {
		_ = os.Rename(newDir, dir)
		return "", nil, err
	}
	old := f.ID
	f.ID = newID
	if err := save(newDir, "rename", old+" → "+newID, f); err != nil {
		_ = writeAtomic(entry, oldEntry)
		_ = os.Rename(newDir, dir)
		return "", nil, err
	}
	return newDir, f, nil
}

// renameBlocked says what outside the store already names the feature by
// its id, or "".
func renameBlocked(f *Feature) string {
	switch {
	case len(f.Confirmations) > 0:
		return "it was confirmed, so its confirmation and any recipe on its items name it"
	case f.Closed != nil:
		return "it is closed"
	case f.Multica != nil:
		return "it is linked to Multica"
	case f.Orca != nil:
		return "it is linked to an Orca run"
	}
	prefix := f.ID + "/"
	if waiters := afterNaming(f.ID, func(a string) bool { return strings.HasPrefix(a, prefix) }); len(waiters) > 0 {
		return "another feature's item waits for it by id (" + strings.Join(waiters, ", ") + ")"
	}
	return ""
}

// writeAtomic replaces path with data through a temporary file beside it,
// so a reader never sees it half written.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0644); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}
