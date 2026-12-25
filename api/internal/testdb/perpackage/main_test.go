package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

func TestDatabaseNameIsPerPackageAndFits(t *testing.T) {
	for _, base := range []string{"cms_test", strings.Repeat("long_base_", 6)} {
		a := databaseName(base, "/src/api/internal/testdb/perpackage")
		b := databaseName(base, "/src/api/cmd/perpackage")
		if a == b {
			t.Errorf("%s: two packages share %s", base, a)
		}
		for _, name := range []string{a, b} {
			if len(name) > 63 || !strings.HasPrefix(name, prefix(base)) {
				t.Errorf("%s: %s (%d bytes) does not fit, or -clean would miss it", base, name, len(name))
			}
		}
	}
}

func TestPrefixIsOfOneBaseOnly(t *testing.T) {
	long := strings.Repeat("a", 40)
	if a, b := prefix(long+"_one"), prefix(long+"_two"); a == b {
		t.Errorf("two bases share %s, so -clean of one drops the other's databases", a)
	}
	if base := long + "_p_x"; strings.HasPrefix(base, prefix(base)) {
		t.Errorf("-clean of %s would drop %s itself", base, base)
	}
}

func TestPrefixKeepsCharactersWhole(t *testing.T) {
	if got := prefix(strings.Repeat("a", 29) + "é"); !utf8.ValidString(got) {
		t.Errorf("prefix = %q, want valid UTF-8", got)
	}
}

func TestWithDatabaseKeepsTheRestOfAConnectionString(t *testing.T) {
	for _, databaseURL := range []string{
		"postgres://cms:secret@db.test:5442/cms_test?sslmode=disable",
		"postgresql://cms:secret@db.test:5442?dbname=cms_test&sslmode=disable",
		"host=db.test port=5442 user=cms password='a://b' dbname=cms_test sslmode=disable",
	} {
		for _, name := range []string{"cms_test_p_db", `it's a \ test_p_db`} {
			own, err := withDatabase(databaseURL, name)
			if err != nil {
				t.Fatal(err)
			}
			config, err := pgx.ParseConfig(own)
			if err != nil {
				t.Errorf("%s: %v", databaseURL, err)
				continue
			}
			if config.Host != "db.test" || config.Port != 5442 || config.User != "cms" || config.Database != name {
				t.Errorf("%s: read as %s@%s:%d/%s", databaseURL, config.User, config.Host, config.Port, config.Database)
			}
		}
	}
}
