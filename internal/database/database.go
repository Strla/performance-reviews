// Package database opens the Postgres connection pools, applies migrations and checks the roles the app connects as.
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// The roles the app connects as; the migrations grant privileges to them by name.
const (
	ownerRole   = "app_owner"
	requestRole = "app_api"
	authRole    = "app_auth"
	workerRole  = "app_worker"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Session settings for each pool. They live here rather than only in the bootstrap script, which most
// installs run once, so a new release reaches every install. A setting in the database URL wins. The
// application name tells the pools apart in pg_stat_activity and the server log.
var (
	// requestSettings bound every request: one statement, a transaction left idle, and a whole transaction.
	// transaction_timeout must stay above the other two, or Postgres ignores them.
	requestSettings = map[string]string{
		"application_name":                    "performance-reviews api",
		"statement_timeout":                   "15s",
		"idle_in_transaction_session_timeout": "30s",
		"transaction_timeout":                 "60s",
	}

	// authSettings are the request pool's, under a name of its own in pg_stat_activity.
	authSettings = withSetting(requestSettings, "application_name", "performance-reviews auth")

	// workerSettings only name the pool: a job may run longer than a request, and app_worker's role settings
	// already end a transaction left idle.
	workerSettings = map[string]string{
		"application_name": "performance-reviews worker",
	}

	// ownerSettings make a migration that waits behind a running request give up instead of queueing every
	// later query on the same table behind it. Migrations themselves may take as long as they need.
	ownerSettings = map[string]string{
		"application_name": "performance-reviews migrate",
		"lock_timeout":     "5s",
	}
)

// OpenRequestPool connects as the app_api role that serves requests.
func OpenRequestPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return open(ctx, url, requestSettings)
}

// OpenAuthPool connects as the app_auth role that starts the sessions of verified passkey sign-ins and single
// sign-ons. Its steps are short single statements, so it gets the request pool's limits.
func OpenAuthPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return open(ctx, url, authSettings)
}

// OpenWorkerPool connects as the app_worker role that runs background jobs.
func OpenWorkerPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return open(ctx, url, workerSettings)
}

func withSetting(settings map[string]string, name, value string) map[string]string {
	copied := maps.Clone(settings)
	copied[name] = value
	return copied
}

// OpenOwnerPool connects as the app_owner role that runs migrations.
func OpenOwnerPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	return open(ctx, url, ownerSettings)
}

// connectTimeout limits each attempt to connect to the database.
const connectTimeout = 5 * time.Second

func open(ctx context.Context, url string, settings map[string]string) (*pgxpool.Pool, error) {
	config, err := poolConfig(url, settings)
	if err != nil {
		return nil, err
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

// poolConfig reads url and adds the app's defaults: the session settings, and a connect timeout, unless the URL
// sets them.
func poolConfig(url string, settings map[string]string) (*pgxpool.Config, error) {
	if url == "" {
		return nil, errors.New("no database URL given")
	}

	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}

	if config.ConnConfig.ConnectTimeout == 0 {
		// Without one, a database that drops packets holds a connection attempt, and every request waiting for a
		// connection from the pool, until the operating system gives up on TCP. connect_timeout in the URL wins.
		config.ConnConfig.ConnectTimeout = connectTimeout
	}

	inOptions := optionSettings(config.ConnConfig.RuntimeParams["options"])
	for name, value := range settings {
		if _, set := config.ConnConfig.RuntimeParams[name]; !set && !inOptions[name] {
			config.ConnConfig.RuntimeParams[name] = value
		}
	}

	return config, nil
}

// optionSettings returns the names of the settings in a connection's options parameter, which a URL can set
// as options=-c%20statement_timeout%3D5s; libpq also accepts the forms "-cname=value" and "--name=value".
func optionSettings(options string) map[string]bool {
	names := map[string]bool{}
	fields := strings.Fields(options)
	for i, field := range fields {
		var setting string
		switch {
		case field == "-c" && i+1 < len(fields):
			setting = fields[i+1]
		case strings.HasPrefix(field, "--"):
			setting = field[2:]
		case strings.HasPrefix(field, "-c"):
			setting = field[2:]
		default:
			continue
		}
		if name, _, found := strings.Cut(setting, "="); found {
			names[strings.ReplaceAll(name, "-", "_")] = true
		}
	}

	return names
}

// appMigrations returns the app's migrations: the SQL files, and River's job queue as a Go migration that runs
// on pool. Every goose provider must know both, or it would take River's version for one it never heard of.
func appMigrations(pool *pgxpool.Pool) (fs.FS, goose.ProviderOption, error) {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, nil, err
	}

	return files, goose.WithGoMigrations(riverMigration(pool)), nil
}

// Migrate applies every migration that has not run yet and returns the versions it applied. The pool must
// connect as the role that owns the tables.
func Migrate(ctx context.Context, pool *pgxpool.Pool) ([]int64, error) {
	files, river, err := appMigrations(pool)
	if err != nil {
		return nil, err
	}

	return migrate(ctx, pool, files, river)
}

func migrate(ctx context.Context, pool *pgxpool.Pool, migrations fs.FS, options ...goose.ProviderOption) (applied []int64, err error) {
	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	// Another instance migrating holds the lock; ask for it every second, for up to five minutes as goose's
	// default does, rather than every five seconds, so the instance waiting starts soon after.
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))
	if err != nil {
		return nil, fmt.Errorf("prepare migration lock: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations, append(options, goose.WithSessionLocker(locker))...)
	if err != nil {
		return nil, fmt.Errorf("prepare migrations: %w", err)
	}

	results, err := provider.Up(ctx)
	if err != nil {
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	applied = make([]int64, 0, len(results))
	for _, result := range results {
		applied = append(applied, result.Source.Version)
	}

	return applied, nil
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
	files, river, err := appMigrations(pool)
	if err != nil {
		return err
	}

	return checkMigrated(ctx, pool, files, river)
}

func checkMigrated(ctx context.Context, pool *pgxpool.Pool, migrations fs.FS, options ...goose.ProviderOption) (err error) {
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

	pending, err := hasPending(ctx, db, migrations, options...)
	if err != nil {
		return fmt.Errorf("check migrations (the database role must be able to read goose_db_version): %w", err)
	}
	if pending {
		return errors.New("the database has migrations that have not been applied; run the migrate command first")
	}

	return nil
}

// hasPending reports whether any migration has not been applied, also one older than the newest applied,
// which goose's HasPending reports as an error instead.
func hasPending(ctx context.Context, db *sql.DB, migrations fs.FS, options ...goose.ProviderOption) (bool, error) {
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations, options...)
	if err != nil {
		return false, err
	}

	statuses, err := provider.Status(ctx)
	if err != nil {
		return false, err
	}

	return slices.ContainsFunc(statuses, func(status *goose.MigrationStatus) bool {
		return status.State == goose.StatePending
	}), nil
}

// SchemaVersions returns the version of the database's schema, the last migration applied, and of the newest
// migration in this binary. A database ahead of the binary means an older release runs on a newer schema.
func SchemaVersions(ctx context.Context, pool *pgxpool.Pool) (database, app int64, err error) {
	files, river, err := appMigrations(pool)
	if err != nil {
		return 0, 0, err
	}

	return schemaVersions(ctx, pool, files, river)
}

func schemaVersions(ctx context.Context, pool *pgxpool.Pool, migrations fs.FS, options ...goose.ProviderOption) (database, app int64, err error) {
	db := stdlib.OpenDBFromPool(pool)
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations, options...)
	if err != nil {
		return 0, 0, fmt.Errorf("prepare migrations: %w", err)
	}

	database, err = provider.GetDBVersion(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("read the schema version: %w", err)
	}

	sources := provider.ListSources()
	if len(sources) > 0 {
		app = sources[len(sources)-1].Version
	}

	return database, app, nil
}

// CheckRequestRole returns an error unless the pool connects as app_api, and as a role that can see and change
// no more than its grants allow; see checkLimitedRole.
func CheckRequestRole(ctx context.Context, pool *pgxpool.Pool) error {
	return checkLimitedRole(ctx, pool, requestRole, "DATABASE_URL")
}

// CheckAuthRole returns an error unless the pool connects as app_auth, and as a role that can see and change no
// more than its grants allow; see checkLimitedRole.
func CheckAuthRole(ctx context.Context, pool *pgxpool.Pool) error {
	return checkLimitedRole(ctx, pool, authRole, "DATABASE_AUTH_URL")
}

// CheckWorkerRole returns an error unless the pool connects as app_worker, and as a role that can see and change
// no more than its grants allow; see checkLimitedRole.
func CheckWorkerRole(ctx context.Context, pool *pgxpool.Pool) error {
	return checkLimitedRole(ctx, pool, workerRole, "DATABASE_WORKER_URL")
}

// checkLimitedRole returns an error if the pool's role is not want, or could see or change more than its
// grants allow: a superuser, a role that bypasses row-level security, a member of either, a role that owns
// tables, or a member of another of the app's roles, which would add that role's grants to its own (app_api
// in app_auth could start the session of any passkey). setting names the URL to fix.
func checkLimitedRole(ctx context.Context, pool *pgxpool.Pool, want, setting string) error {
	var role string
	var superuser, bypassesRLS, ownsTables bool
	var otherRole *string

	err := pool.QueryRow(ctx, `
		SELECT current_user,
		       EXISTS (SELECT FROM pg_roles r WHERE r.rolsuper AND pg_has_role(current_user, r.oid, 'MEMBER')),
		       EXISTS (SELECT FROM pg_roles r WHERE r.rolbypassrls AND pg_has_role(current_user, r.oid, 'MEMBER')),
		       EXISTS (SELECT FROM pg_class c
		               WHERE c.relnamespace = 'public'::regnamespace
		                 AND pg_has_role(current_user, c.relowner, 'MEMBER')),
		       (SELECT min(r.rolname) FROM pg_roles r
		        WHERE r.rolname = ANY($1::text[]) AND r.rolname <> current_user
		          AND pg_has_role(current_user, r.oid, 'MEMBER'))`,
		[]string{ownerRole, requestRole, authRole, workerRole}).Scan(&role, &superuser, &bypassesRLS, &ownsTables, &otherRole)
	if err != nil {
		return fmt.Errorf("check database role: %w", err)
	}

	switch {
	case superuser:
		return fmt.Errorf("database role %q is or can become a superuser; %s must use the %s role", role, setting, want)
	case bypassesRLS:
		return fmt.Errorf("database role %q can bypass row-level security; %s must use the %s role", role, setting, want)
	case ownsTables:
		return fmt.Errorf("database role %q owns tables; %s must use the %s role", role, setting, want)
	case otherRole != nil:
		return fmt.Errorf("database role %q is a member of %s and has its rights too; revoke that membership", role, *otherRole)
	case role != want:
		return fmt.Errorf("database role %q is not %s; %s must use the %s role", role, want, setting, want)
	}

	return nil
}
