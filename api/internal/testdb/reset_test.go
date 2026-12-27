package testdb

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestResetLeavesNoRowsAndRestartsIDs(t *testing.T) {
	pool := Open(t)
	insertDeploy := func() (id int64) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `INSERT INTO deploys (status) VALUES ('succeeded') RETURNING id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := insertDeploy()
	insertDeploy()
	// Reset doesn't name passkey_handles: it goes because it refers to users.
	if _, err := pool.Exec(t.Context(), `INSERT INTO passkey_handles (user_id, rp_id, handle) VALUES ($1, 'example.test', decode(repeat('00', 64), 'hex'))`,
		User(t, pool, "author")); err != nil {
		t.Fatal(err)
	}

	Reset(t, pool)

	var deploys, users, handles int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM deploys), (SELECT count(*) FROM users),
		(SELECT count(*) FROM passkey_handles)`).Scan(&deploys, &users, &handles); err != nil {
		t.Fatal(err)
	}
	if deploys+users+handles != 0 {
		t.Errorf("after Reset: %d deploys, %d users, %d handles, want none", deploys, users, handles)
	}
	if again := insertDeploy(); again != first {
		t.Errorf("first deploy after Reset has id %d, want %d", again, first)
	}
}

// The role is a member of the test user, so it has that user's tables but not
// its superuser attribute.
func TestResetWithoutSuperuser(t *testing.T) {
	pool := Open(t)
	role := "testdb_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	var user string
	if err := pool.QueryRow(t.Context(), `SELECT quote_ident(current_user)`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	var refused *pgconn.PgError
	if _, err := pool.Exec(t.Context(), `CREATE ROLE `+role+` NOSUPERUSER`); err != nil {
		if errors.As(err, &refused) && refused.Code == "42501" {
			t.Skip("the test database user may not create roles")
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP ROLE `+role); err != nil {
			t.Error(err)
		}
	})
	if _, err := pool.Exec(t.Context(), `GRANT `+user+` TO `+role); err != nil {
		if errors.As(err, &refused) && refused.Code == "42501" {
			t.Skip("the test database user may not grant its own rights")
		}
		t.Fatal(err)
	}
	limited := OpenWithParam(t, pool, "role", role)
	insertDeploy := func() (id int64) {
		t.Helper()
		if err := limited.QueryRow(t.Context(), `INSERT INTO deploys (status) VALUES ('succeeded') RETURNING id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := insertDeploy()

	Reset(t, limited)

	if again := insertDeploy(); again != first {
		t.Errorf("first deploy after Reset has id %d, want %d", again, first)
	}
	var deploys int
	if err := limited.QueryRow(t.Context(), `SELECT count(*) FROM deploys`).Scan(&deploys); err != nil {
		t.Fatal(err)
	}
	if deploys != 1 {
		t.Errorf("%d deploys after Reset and one insert, want 1", deploys)
	}
}

func TestWithParamKeepsBothFormsOfAConnectionString(t *testing.T) {
	for _, databaseURL := range []string{
		"postgres://cms:secret@db.test:5442/cms_test?sslmode=disable",
		"postgresql://cms:secret@db.test:5442/cms_test?sslmode=disable",
		"host=db.test port=5442 user=cms password='a://b' dbname=cms_test sslmode=disable",
	} {
		config, err := pgx.ParseConfig(withParam(t, databaseURL, "synchronous_commit", "off"))
		if err != nil {
			t.Errorf("%s: %v", databaseURL, err)
			continue
		}
		if config.Host != "db.test" || config.Port != 5442 || config.Database != "cms_test" || config.RuntimeParams["synchronous_commit"] != "off" {
			t.Errorf("%s: read as %s:%d/%s with %v", databaseURL, config.Host, config.Port, config.Database, config.RuntimeParams)
		}
	}
}
