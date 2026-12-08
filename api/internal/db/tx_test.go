package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func TestInTxCommitsOnSuccessAndRollsBackOnError(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS intx_probe (v text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP TABLE IF EXISTS intx_probe`) })
	if _, err := pool.Exec(ctx, `TRUNCATE intx_probe`); err != nil {
		t.Fatal(err)
	}

	got, err := db.InTx(ctx, pool, func(tx pgx.Tx) (string, error) {
		var v string
		err := tx.QueryRow(ctx, `INSERT INTO intx_probe VALUES ('kept') RETURNING v`).Scan(&v)
		return v, err
	})
	if err != nil || got != "kept" {
		t.Fatalf("InTx = %q, %v; want kept, nil", got, err)
	}

	boom := errors.New("boom")
	got, err = db.InTx(ctx, pool, func(tx pgx.Tx) (string, error) {
		if _, err := tx.Exec(ctx, `INSERT INTO intx_probe VALUES ('dropped')`); err != nil {
			return "", err
		}
		return "dropped", boom
	})
	if !errors.Is(err, boom) || got != "" {
		t.Fatalf("InTx = %q, %v; want zero value and boom", got, err)
	}

	var rows []string
	r, err := pool.Query(ctx, `SELECT v FROM intx_probe ORDER BY v`)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err = pgx.CollectRows(r, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0] != "kept" {
		t.Fatalf("rows = %v, want [kept]", rows)
	}
}
