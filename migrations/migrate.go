// Package migrations packages the SQL migrations with the Controller binary.
package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed *.up.sql
var files embed.FS

// Current reports whether all migrations embedded in this build are recorded.
// A database that has not been initialized has no migration table yet.
func Current(ctx context.Context, tx pgx.Tx) (bool, error) {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('schema_migrations') IS NOT NULL").Scan(&exists); err != nil || !exists {
		return false, err
	}
	names, err := fs.Glob(files, "*.up.sql")
	if err != nil {
		return false, err
	}
	var current bool
	err = tx.QueryRow(ctx, "SELECT count(*) = cardinality($1::text[]) FROM schema_migrations WHERE id = ANY($1)", names).Scan(&current)
	return current, err
}

// Apply runs pending migrations in order, only during explicit administration.
func Apply(ctx context.Context, db *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(61470201);
		    CREATE TABLE IF NOT EXISTS schema_migrations (
		        id text PRIMARY KEY, created_at timestamptz NOT NULL DEFAULT now(),
		        updated_at timestamptz NOT NULL DEFAULT now())`); err != nil {
			return err
		}
		names, err := fs.Glob(files, "*.up.sql")
		if err != nil {
			return err
		}
		for _, name := range names {
			result, err := tx.Exec(ctx, "INSERT INTO schema_migrations (id) VALUES ($1) ON CONFLICT DO NOTHING", name)
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				continue
			}
			sql, err := files.ReadFile(name)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
		return nil
	})
}
