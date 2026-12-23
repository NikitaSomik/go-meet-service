// Package postgrestest gives a test tables of its own in the database the tests share.
package postgrestest

import (
	"context"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const schemaIsDroppedWithin = 10 * time.Second

// EmptyTables is a pool whose connections see empty copies of the tables, in a schema that
// is gone after the test. A test that runs a round over recorded tracks needs them: a round
// takes every unsettled track there is, those of other tests and of a running Meet
// included. The copies have the columns, constraints and indexes of the migrated tables,
// without their foreign keys, which PostgreSQL does not copy.
func EmptyTables(t *testing.T, migrated *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()

	schema := "test_" + strings.ReplaceAll(uuid.NewV7().String(), "-", "")
	mustExec(t, migrated, `CREATE SCHEMA `+schema)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), schemaIsDroppedWithin)
		defer cancel()
		if _, err := migrated.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Errorf("drop the test's schema: %v", err)
		}
	})

	rows, err := migrated.Query(t.Context(), `SELECT tablename FROM pg_tables WHERE schemaname = 'public'`)
	if err != nil {
		t.Fatalf("list the tables: %v", err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("list the tables: %v", err)
	}
	for _, table := range tables {
		mustExec(t, migrated, `CREATE TABLE `+schema+`.`+table+` (LIKE public.`+table+` INCLUDING ALL)`)
	}

	config := migrated.Config()
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatalf("database pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func mustExec(t *testing.T, db *pgxpool.Pool, statement string) {
	t.Helper()

	if _, err := db.Exec(t.Context(), statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}
