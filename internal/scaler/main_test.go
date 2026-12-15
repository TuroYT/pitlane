package scaler

import (
	"os"
	"testing"

	"github.com/TuroYT/pitlane/internal/store"
)

// The stores these tests open are thrown away: no fsync, which on a CI
// runner with a busy disk pushed the package past the test timeout.
func TestMain(m *testing.M) {
	store.NoSyncForTests()
	os.Exit(m.Run())
}
