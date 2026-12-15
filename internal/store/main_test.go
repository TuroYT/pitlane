package store

import (
	"os"
	"testing"
)

// noSync is NoSyncPragma for the migration tests' own connections: they
// build hundreds of databases (TestMigrateWithAnyIndexMissing made 34,428
// fsyncs and ran for 6 minutes on a CI runner with a busy disk).
const noSync = NoSyncPragma

func TestMain(m *testing.M) {
	NoSyncForTests()
	os.Exit(m.Run())
}
