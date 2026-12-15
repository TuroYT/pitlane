package store

import (
	"os"
	"testing"
)

// noSync turns off SQLite's fsync in the databases the tests open: they are
// thrown away, and the migration tests build hundreds of them. On a CI runner
// whose disk was busy, those fsyncs made the package pass the 10-minute
// test timeout (TestMigrateWithAnyIndexMissing alone ran for 6 minutes,
// against 35 s on an idle disk).
const noSync = "_pragma=synchronous(OFF)"

func TestMain(m *testing.M) {
	dsnPragmas += "&" + noSync
	os.Exit(m.Run())
}
