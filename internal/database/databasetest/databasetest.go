// Package databasetest starts a throwaway Postgres for tests, set up by the app's own role bootstrap script.
package databasetest

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// Image is the Postgres image the tests run; `make check-versions` keeps it equal to compose.yaml's.
const Image = "postgres:19-alpine"

var rolePasswords = map[string]string{
	"app_owner":  "owner-password",
	"app_api":    "api-password",
	"app_auth":   "auth-password",
	"app_worker": "worker-password",
}

// Database is a Postgres container set up by deploy/postgres/bootstrap.sql, with a pool per role. Nothing is
// migrated yet.
type Database struct {
	Container    *postgres.PostgresContainer
	SuperuserURL string
	Superuser    *pgxpool.Pool
	Owner        *pgxpool.Pool
	API          *pgxpool.Pool
	Auth         *pgxpool.Pool
	Worker       *pgxpool.Pool
}

// Start starts a Postgres container that is removed when the test ends. Without Docker the test is skipped,
// except in CI, where a skipped test would look like a pass, so there it fails.
func Start(t *testing.T) *Database {
	t.Helper()

	if os.Getenv("CI") == "" {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}

	ctx := t.Context()

	container, err := postgres.Run(ctx, Image,
		postgres.WithDatabase("app"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.WithInitScripts(bootstrapScript(t)),
		testcontainers.WithEnv(map[string]string{
			"APP_DB_OWNER_PASSWORD":  rolePasswords["app_owner"],
			"APP_DB_API_PASSWORD":    rolePasswords["app_api"],
			"APP_DB_AUTH_PASSWORD":   rolePasswords["app_auth"],
			"APP_DB_WORKER_PASSWORD": rolePasswords["app_worker"],
		}),
		postgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatal(err)
	}

	superuserURL, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	database := &Database{Container: container, SuperuserURL: superuserURL}
	database.Superuser = Open(t, superuserURL)
	database.Owner = Open(t, database.RoleURL(t, "app_owner"))
	database.API = Open(t, database.RoleURL(t, "app_api"))
	database.Auth = Open(t, database.RoleURL(t, "app_auth"))
	database.Worker = Open(t, database.RoleURL(t, "app_worker"))

	return database
}

// RoleURL returns the URL that connects as role, one of app_owner, app_api, app_auth and app_worker.
func (d *Database) RoleURL(t *testing.T, role string) string {
	t.Helper()

	parsed, err := url.Parse(d.SuperuserURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(role, rolePasswords[role])

	return parsed.String()
}

// Open opens a pool that is closed when the test ends.
func Open(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()

	pool, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}

	return pool
}

// bootstrapScript finds deploy/postgres/bootstrap.sql from the directory of the package under test.
func bootstrapScript(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, "deploy", "postgres", "bootstrap.sql")
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's directory")
		}
		dir = parent
	}
}
