package testdb

import "testing"

func TestMissingURLFails(t *testing.T) {
	if !missingURLFails("true") {
		t.Error("CI=true with no TEST_DATABASE_URL must fail, not skip")
	}
	if missingURLFails("") {
		t.Error("without CI a missing TEST_DATABASE_URL must still skip")
	}
}
