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

// ownerRole is the role that owns the tables; the migrations grant privileges in its name.
const ownerRole = "app_owner"

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Session settings for each pool. They live here rather than only in the bootstrap script, which most
// installs run once, so a new release reaches every install. A setting in the database URL wins.
var (
	// requestSettings bound every request: one statement, a transaction left idle, and a whole transaction.
	// transaction_timeout must stay above the other two, or Postgres ignores them.
	requestSettings = map[string]string{
		"statement_timeout":                   "15s",
		"idle_in_transaction_session_timeout": "30s",
		"transaction_timeout":                 "60s",
	}

	// ownerSettings make a migration that waits behind a running request give up instead of queueing every
	// later query on the same table behind it. Migrations themselves may take as long as they need.
	ownerSettings = map[string]string{
		"lock_timeout": "5s",
	}
)

// OpenRequestPool connects as the app_api role that serves requests.
func OpenRequestPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return open(ctx, url, requestSettings)
}

// OpenOwnerPool connects as the app_owner role that runs migrations.
func OpenOwnerPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return open(ctx, url, ownerSettings)
}

func open(ctx context.Context, url string, settings map[string]string) (*pgxpool.Pool, error) {
	if url == "" {
		return nil, errors.New("no database URL given")
	}

	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}

	for name, value := range settings {
		if _, set := config.ConnConfig.RuntimeParams[name]; !set {
			config.ConnConfig.RuntimeParams[name] = value
		}
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)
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

// CheckOwnerRole returns an error unless the pool connects as app_owner. Run as any other role, migrations
// would leave tables owned by that role, and the next migration would fail.
func CheckOwnerRole(ctx context.Context, pool *pgxpool.Pool) error {
	var role string
	if err := pool.QueryRow(ctx, "SELECT current_user").Scan(&role); err != nil {
		return fmt.Errorf("check database role: %w", err)
	}

	if role != ownerRole {
		return fmt.Errorf("database role %q cannot run migrations; DATABASE_OWNER_URL must use the %s role", role, ownerRole)
	}

	return nil
}

// CheckMigrated returns an error unless every migration has been applied.
func CheckMigrated(ctx context.Context, pool *pgxpool.Pool) error {
	migrations, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}

	return checkMigrated(ctx, pool, migrations)
}

func checkMigrated(ctx context.Context, pool *pgxpool.Pool, migrations fs.FS) (err error) {
	// Without this check, goose would try to create its version table and fail after several retries.
	var versionTableExists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass('goose_db_version') IS NOT NULL").Scan(&versionTableExists); err != nil {
		return fmt.Errorf("check migrations: %w", err)
	}
	if !versionTableExists {
		return errors.New("the database has not been migrated; run the migrate command first")
	}

	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	pending, err := hasPending(ctx, db, migrations)
	if err != nil {
		return fmt.Errorf("check migrations (DATABASE_URL must use the app_api role): %w", err)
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
// a superuser, a role that bypasses row-level security, a member of either, or a role that owns tables.
func CheckRequestRole(ctx context.Context, pool *pgxpool.Pool) error {
	var role string
	var superuser, bypassesRLS, ownsTables bool

	err := pool.QueryRow(ctx, `
		SELECT current_user,
		       EXISTS (SELECT FROM pg_roles r WHERE r.rolsuper AND pg_has_role(current_user, r.oid, 'MEMBER')),
		       EXISTS (SELECT FROM pg_roles r WHERE r.rolbypassrls AND pg_has_role(current_user, r.oid, 'MEMBER')),
		       EXISTS (SELECT FROM pg_class c
		               WHERE c.relnamespace = 'public'::regnamespace
		                 AND pg_has_role(current_user, c.relowner, 'MEMBER'))`).Scan(&role, &superuser, &bypassesRLS, &ownsTables)
	if err != nil {
		return fmt.Errorf("check database role: %w", err)
	}

	switch {
	case superuser:
		return fmt.Errorf("database role %q is or can become a superuser; DATABASE_URL must use the app_api role", role)
	case bypassesRLS:
		return fmt.Errorf("database role %q can bypass row-level security; DATABASE_URL must use the app_api role", role)
	case ownsTables:
		return fmt.Errorf("database role %q owns tables; DATABASE_URL must use the app_api role", role)
	}

	return nil
}
