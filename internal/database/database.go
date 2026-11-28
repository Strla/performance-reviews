// Package database opens the Postgres connection pools, applies migrations and checks the roles the app connects as.
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Open connects to Postgres and checks the connection before returning the pool.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	if url == "" {
		return nil, errors.New("no database URL given")
	}

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return pool, nil
}

// Migrate applies every migration that has not run yet. The pool must connect as the role that owns the tables.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	migrations, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}

	return migrate(ctx, pool, migrations)
}

func migrate(ctx context.Context, pool *pgxpool.Pool, migrations fs.FS) (err error) {
	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("prepare migration lock: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations, goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}

	return nil
}

// CheckMigrated returns an error unless every migration has been applied.
func CheckMigrated(ctx context.Context, pool *pgxpool.Pool) (err error) {
	migrations, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}

	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	pending, err := hasPending(ctx, db, migrations)
	if err != nil {
		return fmt.Errorf("check migrations (run the migrate command first): %w", err)
	}
	if pending {
		return errors.New("the database has migrations that have not been applied; run the migrate command first")
	}

	return nil
}

func hasPending(ctx context.Context, db *sql.DB, migrations fs.FS) (bool, error) {
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations)
	if err != nil {
		return false, err
	}

	return provider.HasPending(ctx)
}

// CheckRequestRole returns an error if the pool's role could see or change more than its grants allow:
// a superuser, a role that bypasses row-level security, or one that owns tables.
func CheckRequestRole(ctx context.Context, pool *pgxpool.Pool) error {
	var role string
	var superuser, bypassesRLS, ownsTables bool

	err := pool.QueryRow(ctx, `
		SELECT r.rolname, r.rolsuper, r.rolbypassrls,
		       EXISTS (SELECT FROM pg_class c
		               WHERE c.relnamespace = 'public'::regnamespace
		                 AND pg_has_role(current_user, c.relowner, 'MEMBER'))
		FROM pg_roles r
		WHERE r.rolname = current_user`).Scan(&role, &superuser, &bypassesRLS, &ownsTables)
	if err != nil {
		return fmt.Errorf("check database role: %w", err)
	}

	switch {
	case superuser:
		return fmt.Errorf("database role %q is a superuser; DATABASE_URL must use the app_api role", role)
	case bypassesRLS:
		return fmt.Errorf("database role %q bypasses row-level security; DATABASE_URL must use the app_api role", role)
	case ownsTables:
		return fmt.Errorf("database role %q owns tables; DATABASE_URL must use the app_api role", role)
	}

	return nil
}
