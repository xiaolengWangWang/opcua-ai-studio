package recorder

import "testing"

func TestSQLiteDriverIsUnifiedPureGo(t *testing.T) {
	if driverName != "sqlite" {
		t.Fatalf("SQLite driver must be modernc pure-Go on every platform, got %q", driverName)
	}
}
