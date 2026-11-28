package database

import (
	"io"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const bootstrapScript = "../../deploy/postgres/bootstrap.sql"

var rolePasswords = map[string]string{
	"app_owner":  "owner-password",
	"app_api":    "api-password",
	"app_worker": "worker-password",
}

// testDatabase is a Postgres container set up by the real bootstrap script, with a pool per role.
type testDatabase struct {
	container    *postgres.PostgresContainer
	superuserURL string
	superuser    *pgxpool.Pool
	owner        *pgxpool.Pool
	api          *pgxpool.Pool
	worker       *pgxpool.Pool
}

func startPostgres(t *testing.T) *testDatabase {
	t.Helper()

	// Skip without Docker locally, but fail in CI, where a skipped test would look like a pass.
	if os.Getenv("CI") == "" {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}

	ctx := t.Context()

	container, err := postgres.Run(ctx, "postgres:19-alpine",
		postgres.WithDatabase("app"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.WithInitScripts(bootstrapScript),
		testcontainers.WithEnv(map[string]string{
			"APP_DB_OWNER_PASSWORD":  rolePasswords["app_owner"],
			"APP_DB_API_PASSWORD":    rolePasswords["app_api"],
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

	return &testDatabase{
		container:    container,
		superuserURL: superuserURL,
		superuser:    openPool(t, superuserURL),
		owner:        openPool(t, roleURL(t, superuserURL, "app_owner")),
		api:          openPool(t, roleURL(t, superuserURL, "app_api")),
		worker:       openPool(t, roleURL(t, superuserURL, "app_worker")),
	}
}

func roleURL(t *testing.T, superuserURL, role string) string {
	t.Helper()

	parsed, err := url.Parse(superuserURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(role, rolePasswords[role])

	return parsed.String()
}

func openPool(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()

	pool, err := open(t.Context(), url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	return pool
}

// withPendingMigration returns the app's migrations plus one that has not been applied.
func withPendingMigration(t *testing.T) fstest.MapFS {
	t.Helper()

	migrations, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}

	files := fstest.MapFS{}
	err = fs.WalkDir(migrations, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(migrations, path)
		files[path] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	files["99999_pending.sql"] = &fstest.MapFile{Data: []byte("-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 1;\n")}

	return files
}

func tableExists(t *testing.T, pool *pgxpool.Pool, name string) bool {
	t.Helper()

	var exists bool
	if err := pool.QueryRow(t.Context(), "SELECT to_regclass($1) IS NOT NULL", "public."+name).Scan(&exists); err != nil {
		t.Fatal(err)
	}

	return exists
}

func TestMigrate(t *testing.T) {
	t.Parallel()
	db := startPostgres(t)

	start := time.Now()
	err := CheckMigrated(t.Context(), db.api)
	if err == nil || !strings.Contains(err.Error(), "has not been migrated") {
		t.Fatalf("CheckMigrated before migrating: err = %v, want \"has not been migrated\"", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("CheckMigrated took %v on an unmigrated database, want under a second", elapsed)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		if err := Migrate(t.Context(), db.owner); err != nil {
			t.Fatalf("migrate attempt %d: %v", attempt, err)
		}
	}

	if !tableExists(t, db.owner, "organizations") {
		t.Fatal("organizations table was not created")
	}

	if err := CheckMigrated(t.Context(), db.api); err != nil {
		t.Fatalf("CheckMigrated after migrating: %v", err)
	}

	err = checkMigrated(t.Context(), db.api, withPendingMigration(t))
	if err == nil || !strings.Contains(err.Error(), "have not been applied") {
		t.Fatalf("CheckMigrated with a pending migration: err = %v, want \"have not been applied\"", err)
	}
}

func TestPoolSettings(t *testing.T) {
	t.Parallel()
	db := startPostgres(t)
	ctx := t.Context()

	setting := func(pool *pgxpool.Pool, name string) (value, source string) {
		t.Helper()

		err := pool.QueryRow(ctx, "SELECT current_setting($1), source FROM pg_settings WHERE name = $1", name).Scan(&value, &source)
		if err != nil {
			t.Fatal(err)
		}

		return value, source
	}

	requestPool, err := OpenRequestPool(ctx, roleURL(t, db.superuserURL, "app_api"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(requestPool.Close)

	for name, want := range map[string]string{
		"statement_timeout":                   "15s",
		"idle_in_transaction_session_timeout": "30s",
		"transaction_timeout":                 "1min",
	} {
		if value, source := setting(requestPool, name); value != want || source != "client" {
			t.Errorf("request pool %s = %s (from %s), want %s set by the app", name, value, source, want)
		}
	}

	overridden, err := OpenRequestPool(ctx, roleURL(t, db.superuserURL, "app_api")+"&statement_timeout=5s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(overridden.Close)

	if value, _ := setting(overridden, "statement_timeout"); value != "5s" {
		t.Errorf("statement_timeout from the URL = %s, want 5s", value)
	}

	ownerPool, err := OpenOwnerPool(ctx, roleURL(t, db.superuserURL, "app_owner"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ownerPool.Close)

	if value, _ := setting(ownerPool, "lock_timeout"); value != "5s" {
		t.Errorf("owner pool lock_timeout = %s, want 5s", value)
	}
}

func TestMigrateFromSeveralInstancesAtOnce(t *testing.T) {
	t.Parallel()
	db := startPostgres(t)

	firstRelease := fstest.MapFS{
		"00001_create_first.sql": {Data: []byte("-- +goose Up\nCREATE TABLE first (id int);\n-- +goose Down\nDROP TABLE first;\n")},
	}
	if err := migrate(t.Context(), db.owner, firstRelease); err != nil {
		t.Fatal(err)
	}

	secondRelease := fstest.MapFS{
		"00001_create_first.sql":  firstRelease["00001_create_first.sql"],
		"00002_create_second.sql": {Data: []byte("-- +goose Up\nSELECT pg_sleep(0.5);\nCREATE TABLE second (id int);\n-- +goose Down\nDROP TABLE second;\n")},
	}

	const instances = 3
	errs := make([]error, instances)

	var wg sync.WaitGroup
	for instance := range instances {
		wg.Go(func() {
			errs[instance] = migrate(t.Context(), db.owner, secondRelease)
		})
	}
	wg.Wait()

	for instance, err := range errs {
		if err != nil {
			t.Errorf("instance %d: %v", instance, err)
		}
	}

	if !tableExists(t, db.owner, "second") {
		t.Fatal("second table was not created")
	}
}

func TestRoles(t *testing.T) {
	t.Parallel()
	db := startPostgres(t)
	ctx := t.Context()

	if err := Migrate(ctx, db.owner); err != nil {
		t.Fatal(err)
	}

	t.Run("the request role passes the startup check", func(t *testing.T) {
		if err := CheckRequestRole(ctx, db.api); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("the owner and the superuser fail the startup check", func(t *testing.T) {
		for name, pool := range map[string]*pgxpool.Pool{"app_owner": db.owner, "superuser": db.superuser} {
			if err := CheckRequestRole(ctx, pool); err == nil {
				t.Errorf("%s passed the request-role check", name)
			}
		}
	})

	t.Run("members of a superuser or a bypassing role fail the startup check", func(t *testing.T) {
		statements := []string{
			"CREATE ROLE superuser_member LOGIN PASSWORD 'member' IN ROLE postgres",
			"CREATE ROLE bypasser NOLOGIN BYPASSRLS",
			"CREATE ROLE bypasser_member LOGIN PASSWORD 'member' IN ROLE bypasser",
			"GRANT CONNECT ON DATABASE app TO superuser_member, bypasser_member",
		}
		for _, statement := range statements {
			if _, err := db.superuser.Exec(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}

		for role, want := range map[string]string{"superuser_member": "superuser", "bypasser_member": "bypass row-level security"} {
			memberURL, err := url.Parse(db.superuserURL)
			if err != nil {
				t.Fatal(err)
			}
			memberURL.User = url.UserPassword(role, "member")

			err = CheckRequestRole(ctx, openPool(t, memberURL.String()))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want it to mention %q", role, err, want)
			}
		}
	})

	t.Run("only app_owner may run migrations", func(t *testing.T) {
		if err := CheckOwnerRole(ctx, db.owner); err != nil {
			t.Errorf("app_owner: %v", err)
		}
		for name, pool := range map[string]*pgxpool.Pool{"app_api": db.api, "superuser": db.superuser} {
			if err := CheckOwnerRole(ctx, pool); err == nil {
				t.Errorf("%s passed the owner-role check", name)
			}
		}
	})

	t.Run("no role but the owner can change the schema", func(t *testing.T) {
		for name, pool := range map[string]*pgxpool.Pool{"app_api": db.api, "app_worker": db.worker} {
			_, err := pool.Exec(ctx, "CREATE TABLE intruder (id int)")
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s CREATE TABLE: err = %v, want permission denied", name, err)
			}
		}
	})

	t.Run("only the grants the migrations make exist, on tables, columns and functions", func(t *testing.T) {
		// Every privilege that anyone but the owner holds, PUBLIC included.
		rows, err := db.owner.Query(ctx, `
			WITH grants AS (
				SELECT c.relname AS object, a.grantee, a.privilege_type, c.relowner AS owner
				FROM pg_class c, aclexplode(c.relacl) a
				WHERE c.relnamespace = 'public'::regnamespace
				UNION ALL
				SELECT c.relname || '.' || att.attname, a.grantee, a.privilege_type, c.relowner
				FROM pg_attribute att JOIN pg_class c ON c.oid = att.attrelid, aclexplode(att.attacl) a
				WHERE c.relnamespace = 'public'::regnamespace
				UNION ALL
				SELECT p.proname || '()', a.grantee, a.privilege_type, p.proowner
				FROM pg_proc p, aclexplode(p.proacl) a
				WHERE p.pronamespace = 'public'::regnamespace
			)
			SELECT object || ' ' || CASE WHEN grantee = 0 THEN 'PUBLIC' ELSE grantee::regrole::text END || ' ' || privilege_type
			FROM grants
			WHERE grantee <> owner
			ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}

		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}

		want := []string{
			"current_person_id() app_api EXECUTE",
			"current_person_id() app_worker EXECUTE",
			"goose_db_version app_api SELECT",
			"people app_api INSERT",
			"people app_api SELECT",
			"people app_api UPDATE",
		}
		if !slices.Equal(got, want) {
			t.Errorf("privileges = %q, want %q", got, want)
		}
	})

	t.Run("new functions are not executable by other roles", func(t *testing.T) {
		if _, err := db.owner.Exec(ctx, "CREATE FUNCTION answer() RETURNS int LANGUAGE sql AS 'SELECT 42'"); err != nil {
			t.Fatal(err)
		}

		var answer int
		err := db.api.QueryRow(ctx, "SELECT answer()").Scan(&answer)
		if err == nil || !strings.Contains(err.Error(), "permission denied for function answer") {
			t.Errorf("app_api calling the function: err = %v, want permission denied", err)
		}
	})

	t.Run("organizations get time-ordered ids", func(t *testing.T) {
		var version int
		err := db.owner.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Example') RETURNING uuid_extract_version(id)").Scan(&version)
		if err != nil {
			t.Fatal(err)
		}
		if version != 7 {
			t.Errorf("id version = %d, want 7", version)
		}
	})

	t.Run("the bootstrap script can run again", func(t *testing.T) {
		code, output, err := db.container.Exec(ctx, []string{"psql", "-U", "postgres", "-d", "app", "-f", "/docker-entrypoint-initdb.d/bootstrap.sql"})
		if err != nil {
			t.Fatal(err)
		}
		if code != 0 {
			out, _ := io.ReadAll(output)
			t.Fatalf("second bootstrap run exited %d: %s", code, out)
		}

		// Fresh pools, so the roles log in with their passwords again.
		for _, role := range []string{"app_owner", "app_api", "app_worker"} {
			if err := openPool(t, roleURL(t, db.superuserURL, role)).Ping(ctx); err != nil {
				t.Errorf("%s cannot log in after the second run: %v", role, err)
			}
		}
	})
}
