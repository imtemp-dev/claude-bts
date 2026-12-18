package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/imtemp-dev/claude-bts/internal/feature"
)

// testStoreSet marks a process whose feature store a TestMain already set.
const testStoreSet = "BTS_TEST_FEATURE_STORE_SET"

// TestMain gives the package a feature store of its own.  A recipe bound
// to a feature id is looked up by id in the store when its recorded
// directory is gone (feature.Find, behind attemptDir and
// state.FeatureClaimPath), and a test's made-up "f-001" must never find
// the user's (bts #316).  Tests that build a store set their own.  A test
// that runs the binary again (a re-exec'd child) inherits the store, or
// the one the test set, and keeps it.
func TestMain(m *testing.M) {
	if os.Getenv(testStoreSet) != "" && strings.TrimSpace(os.Getenv(feature.StoreEnv)) != "" {
		os.Exit(m.Run())
	}
	store, err := os.MkdirTemp("", "bts-cli-test-store-")
	if err != nil {
		panic(err)
	}
	os.Setenv(feature.StoreEnv, store)
	os.Setenv(testStoreSet, "1")
	code := m.Run()
	os.RemoveAll(store)
	os.Exit(code)
}
