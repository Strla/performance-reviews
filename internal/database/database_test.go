package database

import (
	"io"
	"io/fs"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/strla/performance-reviews/internal/database/databasetest"
)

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
	db := databasetest.Start(t)

	start := time.Now()
	err := CheckMigrated(t.Context(), db.API)
	if err == nil || !strings.Contains(err.Error(), "has not been migrated") {
		t.Fatalf("CheckMigrated before migrating: err = %v, want \"has not been migrated\"", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("CheckMigrated took %v on an unmigrated database, want under a second", elapsed)
	}

	files, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	// River's job queue is a Go migration besides the SQL files.
	migrations := len(files) + 1
	applied, err := Migrate(t.Context(), db.Owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != migrations || applied[0] != 1 || !slices.IsSorted(applied) {
		t.Errorf("first run applied %v, want every one of the %d migrations in order", applied, migrations)
	}

	applied, err = Migrate(t.Context(), db.Owner)
	if err != nil || len(applied) != 0 {
		t.Fatalf("second run applied %v, %v; want nothing", applied, err)
	}

	for _, table := range []string{"organizations", "river_job"} {
		if !tableExists(t, db.Owner, table) {
			t.Fatalf("%s table was not created", table)
		}
	}

	if err := CheckMigrated(t.Context(), db.API); err != nil {
		t.Fatalf("CheckMigrated after migrating: %v", err)
	}

	err = checkMigrated(t.Context(), db.API, withPendingMigration(t), goose.WithGoMigrations(riverMigration(db.API)))
	if err == nil || !strings.Contains(err.Error(), "have not been applied") {
		t.Fatalf("CheckMigrated with a pending migration: err = %v, want \"have not been applied\"", err)
	}

	databaseVersion, appVersion, err := SchemaVersions(t.Context(), db.API)
	if err != nil || databaseVersion != appVersion || appVersion != int64(migrations) {
		t.Errorf("SchemaVersions = %d, %d, %v; want both %d", databaseVersion, appVersion, err, migrations)
	}

	// An older release, which knows only the first three migrations, sees a newer schema.
	older := fstest.MapFS{}
	for _, name := range files[:3] {
		data, err := fs.ReadFile(migrationFiles, name)
		if err != nil {
			t.Fatal(err)
		}
		older[strings.TrimPrefix(name, "migrations/")] = &fstest.MapFile{Data: data}
	}
	databaseVersion, appVersion, err = schemaVersions(t.Context(), db.API, older)
	if err != nil || databaseVersion != int64(migrations) || appVersion != 3 {
		t.Errorf("an older release's SchemaVersions = %d, %d, %v; want %d and 3", databaseVersion, appVersion, err, migrations)
	}
}

// River's job queue is a Go migration, which serve must count among the pending ones, also below the newest
// migration applied: here goose's record of it is gone, as if it had never run.
func TestCheckMigratedCountsRiversMigration(t *testing.T) {
	t.Parallel()
	db := databasetest.Start(t)

	if _, err := Migrate(t.Context(), db.Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Owner.Exec(t.Context(), "DELETE FROM goose_db_version WHERE version_id = 7"); err != nil {
		t.Fatal(err)
	}

	err := CheckMigrated(t.Context(), db.API)
	if err == nil || !strings.Contains(err.Error(), "have not been applied") {
		t.Errorf("CheckMigrated without River's migration: err = %v, want \"have not been applied\"", err)
	}
}

// Every Down section runs, back to an empty schema, and the migrations apply again after it.
func TestMigrationsGoDownAndUpAgain(t *testing.T) {
	t.Parallel()
	db := databasetest.Start(t)
	ctx := t.Context()

	if _, err := Migrate(ctx, db.Owner); err != nil {
		t.Fatal(err)
	}

	files, river, err := appMigrations(db.Owner)
	if err != nil {
		t.Fatal(err)
	}
	conn := stdlib.OpenDBFromPool(db.Owner)
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, conn, files, river)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := provider.DownTo(ctx, 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	for _, table := range []string{"organizations", "river_job", "river_migration"} {
		if tableExists(t, db.Owner, table) {
			t.Fatalf("%s is still there after going all the way down", table)
		}
	}

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if err := CheckMigrated(ctx, db.API); err != nil {
		t.Fatalf("after going down and up again: %v", err)
	}
}

func TestOptionSettings(t *testing.T) {
	tests := []struct {
		options string
		want    []string
	}{
		{options: "", want: nil},
		{options: "-c statement_timeout=5s", want: []string{"statement_timeout"}},
		{options: "-cstatement_timeout=5s -c lock_timeout=1s", want: []string{"lock_timeout", "statement_timeout"}},
		{options: "--idle-in-transaction-session-timeout=1min", want: []string{"idle_in_transaction_session_timeout"}},
		{options: "-c", want: nil},
		{options: "--verbose", want: nil},
	}

	for _, test := range tests {
		got := slices.Sorted(maps.Keys(optionSettings(test.options)))
		if !slices.Equal(got, test.want) {
			t.Errorf("optionSettings(%q) = %q, want %q", test.options, got, test.want)
		}
	}
}

func TestPoolSettings(t *testing.T) {
	t.Parallel()
	db := databasetest.Start(t)
	ctx := t.Context()

	setting := func(pool *pgxpool.Pool, name string) (value, source string) {
		t.Helper()

		err := pool.QueryRow(ctx, "SELECT current_setting($1), source FROM pg_settings WHERE name = $1", name).Scan(&value, &source)
		if err != nil {
			t.Fatal(err)
		}

		return value, source
	}

	requestPool, err := OpenRequestPool(ctx, db.RoleURL(t, "app_api"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(requestPool.Close)

	for name, want := range map[string]string{
		"application_name":                    "performance-reviews api",
		"statement_timeout":                   "15s",
		"idle_in_transaction_session_timeout": "30s",
		"transaction_timeout":                 "1min",
	} {
		if value, source := setting(requestPool, name); value != want || source != "client" {
			t.Errorf("request pool %s = %s (from %s), want %s set by the app", name, value, source, want)
		}
	}

	overridden, err := OpenRequestPool(ctx, db.RoleURL(t, "app_api")+"&statement_timeout=5s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(overridden.Close)

	if value, _ := setting(overridden, "statement_timeout"); value != "5s" {
		t.Errorf("statement_timeout from the URL = %s, want 5s", value)
	}

	inOptions, err := OpenRequestPool(ctx, db.RoleURL(t, "app_api")+"&options=-c%20statement_timeout%3D7s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inOptions.Close)

	if value, _ := setting(inOptions, "statement_timeout"); value != "7s" {
		t.Errorf("statement_timeout from the URL's options = %s, want 7s", value)
	}

	ownerPool, err := OpenOwnerPool(ctx, db.RoleURL(t, "app_owner"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ownerPool.Close)

	if value, _ := setting(ownerPool, "lock_timeout"); value != "5s" {
		t.Errorf("owner pool lock_timeout = %s, want 5s", value)
	}

	authPool, err := OpenAuthPool(ctx, db.RoleURL(t, "app_auth"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(authPool.Close)

	for pool, want := range map[*pgxpool.Pool]string{ownerPool: "performance-reviews migrate", authPool: "performance-reviews auth"} {
		if value, _ := setting(pool, "application_name"); value != want {
			t.Errorf("application_name = %q, want %q", value, want)
		}
	}
}

func TestMigrateFromSeveralInstancesAtOnce(t *testing.T) {
	t.Parallel()
	db := databasetest.Start(t)

	firstRelease := fstest.MapFS{
		"00001_create_first.sql": {Data: []byte("-- +goose Up\nCREATE TABLE first (id int);\n-- +goose Down\nDROP TABLE first;\n")},
	}
	if _, err := migrate(t.Context(), db.Owner, firstRelease); err != nil {
		t.Fatal(err)
	}

	secondRelease := fstest.MapFS{
		"00001_create_first.sql":  firstRelease["00001_create_first.sql"],
		"00002_create_second.sql": {Data: []byte("-- +goose Up\nSELECT pg_sleep(0.5);\nCREATE TABLE second (id int);\n-- +goose Down\nDROP TABLE second;\n")},
	}

	const instances = 3
	errs := make([]error, instances)

	start := time.Now()
	var wg sync.WaitGroup
	for instance := range instances {
		wg.Go(func() {
			_, errs[instance] = migrate(t.Context(), db.Owner, secondRelease)
		})
	}
	wg.Wait()

	for instance, err := range errs {
		if err != nil {
			t.Errorf("instance %d: %v", instance, err)
		}
	}
	// The instances that waited ask for the lock every second, so they finish soon after the first one.
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Errorf("migrating from %d instances took %v, want under 4s", instances, elapsed)
	}

	if !tableExists(t, db.Owner, "second") {
		t.Fatal("second table was not created")
	}
}

// Each test's database is a copy of the one the bootstrap script set up. Postgres copies it without its
// database-level privileges, and databasetest grants them again; they must stay the script's.
func TestDatabasesForTestsHaveTheBootstrapPrivileges(t *testing.T) {
	t.Parallel()
	db := databasetest.Start(t)

	var copied, bootstrapped []string
	err := db.Superuser.QueryRow(t.Context(), `
		SELECT
			(SELECT array_agg(acl::text ORDER BY acl::text) FROM pg_database, unnest(datacl) AS acl WHERE datname = current_database()),
			(SELECT array_agg(acl::text ORDER BY acl::text) FROM pg_database, unnest(datacl) AS acl WHERE datname = 'app')`,
	).Scan(&copied, &bootstrapped)
	if err != nil {
		t.Fatal(err)
	}
	if len(bootstrapped) == 0 || !slices.Equal(copied, bootstrapped) {
		t.Errorf("privileges on the test's database = %v, want the bootstrapped database's %v", copied, bootstrapped)
	}
}

// TestRoles creates roles and runs the bootstrap script again, which changes the roles of the whole server, so it
// runs on a server of its own.
func TestRoles(t *testing.T) {
	t.Parallel()
	db := databasetest.StartServer(t)
	ctx := t.Context()

	if _, err := Migrate(ctx, db.Owner); err != nil {
		t.Fatal(err)
	}

	t.Run("the request, auth and worker roles pass their startup checks", func(t *testing.T) {
		if err := CheckRequestRole(ctx, db.API); err != nil {
			t.Error(err)
		}
		if err := CheckAuthRole(ctx, db.Auth); err != nil {
			t.Error(err)
		}
		if err := CheckWorkerRole(ctx, db.Worker); err != nil {
			t.Error(err)
		}
	})

	t.Run("a role that is a member of another of the app's roles fails the startup check", func(t *testing.T) {
		if _, err := db.Superuser.Exec(ctx, "GRANT app_auth TO app_api"); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := db.Superuser.Exec(ctx, "REVOKE app_auth FROM app_api"); err != nil {
				t.Error(err)
			}
		}()

		if err := CheckRequestRole(ctx, db.API); err == nil || !strings.Contains(err.Error(), "member of app_auth") {
			t.Errorf("app_api in app_auth: err = %v, want it to name the membership", err)
		}
	})

	t.Run("each role passes only its own startup check", func(t *testing.T) {
		if err := CheckRequestRole(ctx, db.Auth); err == nil || !strings.Contains(err.Error(), "DATABASE_URL must use the app_api role") {
			t.Errorf("app_auth as the request role: err = %v", err)
		}
		if err := CheckAuthRole(ctx, db.API); err == nil || !strings.Contains(err.Error(), "DATABASE_AUTH_URL must use the app_auth role") {
			t.Errorf("app_api as the auth role: err = %v", err)
		}
		if err := CheckWorkerRole(ctx, db.API); err == nil || !strings.Contains(err.Error(), "DATABASE_WORKER_URL must use the app_worker role") {
			t.Errorf("app_api as the worker role: err = %v", err)
		}
	})

	t.Run("the owner and the superuser fail the startup check", func(t *testing.T) {
		for name, pool := range map[string]*pgxpool.Pool{"app_owner": db.Owner, "superuser": db.Superuser} {
			if err := CheckRequestRole(ctx, pool); err == nil {
				t.Errorf("%s passed the request-role check", name)
			}
			if err := CheckWorkerRole(ctx, pool); err == nil {
				t.Errorf("%s passed the worker-role check", name)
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
			if _, err := db.Superuser.Exec(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}

		for role, want := range map[string]string{"superuser_member": "superuser", "bypasser_member": "bypass row-level security"} {
			memberURL, err := url.Parse(db.SuperuserURL)
			if err != nil {
				t.Fatal(err)
			}
			memberURL.User = url.UserPassword(role, "member")

			err = CheckRequestRole(ctx, databasetest.Open(t, memberURL.String()))
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want it to mention %q", role, err, want)
			}
		}
	})

	t.Run("only app_owner may run migrations", func(t *testing.T) {
		if err := CheckOwnerRole(ctx, db.Owner); err != nil {
			t.Errorf("app_owner: %v", err)
		}
		for name, pool := range map[string]*pgxpool.Pool{"app_api": db.API, "superuser": db.Superuser} {
			if err := CheckOwnerRole(ctx, pool); err == nil {
				t.Errorf("%s passed the owner-role check", name)
			}
		}
	})

	t.Run("no role but the owner can change the schema", func(t *testing.T) {
		for name, pool := range map[string]*pgxpool.Pool{"app_api": db.API, "app_auth": db.Auth, "app_worker": db.Worker} {
			_, err := pool.Exec(ctx, "CREATE TABLE intruder (id int)")
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s CREATE TABLE: err = %v, want permission denied", name, err)
			}
		}
	})

	t.Run("only the grants the migrations make exist, on tables, columns and functions", func(t *testing.T) {
		// Every privilege that anyone but the owner holds, PUBLIC included.
		rows, err := db.Owner.Query(ctx, `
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
			WHERE grantee <> owner`)
		if err != nil {
			t.Fatal(err)
		}

		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)

		want := []string{
			"audit_events app_api INSERT",
			"audit_events app_api SELECT",
			"begin_oidc_flow() app_auth EXECUTE",
			"begin_passkey_registration() app_api EXECUTE",
			"begin_passkey_sign_in() app_auth EXECUTE",
			"complete_setup() app_api EXECUTE",
			"consume_login_link() app_api EXECUTE",
			"create_email_code() app_api EXECUTE",
			"create_setup_link() app_api EXECUTE",
			"current_organization_id() app_api EXECUTE",
			"current_person_id() app_api EXECUTE",
			"current_person_id() app_worker EXECUTE",
			"current_person_is_admin() app_api EXECUTE",
			"current_session_is_recent() app_api EXECUTE",
			"departments app_api DELETE",
			"departments app_api SELECT",
			"departments.name app_api INSERT",
			"departments.name app_api UPDATE",
			"departments.organization_id app_api INSERT",
			"email_code_id() app_api EXECUTE",
			"end_other_sessions() app_api EXECUTE",
			"end_session() app_api EXECUTE",
			"goose_db_version app_api SELECT",
			"hit_rate_limit() app_api EXECUTE",
			"lock_reporting_lines() app_api EXECUTE",
			"organizations app_api SELECT",
			"passkey_sign_in_keys app_auth SELECT",
			"passkey_users app_api INSERT",
			"passkey_users app_api SELECT",
			"passkeys app_api DELETE",
			"passkeys app_api INSERT",
			"passkeys app_api SELECT",
			"passkeys.name app_api UPDATE",
			"people app_api SELECT",
			"people.deactivated_at app_api UPDATE",
			"people.department_id app_api INSERT",
			"people.department_id app_api UPDATE",
			"people.email app_api INSERT",
			"people.email app_api UPDATE",
			"people.manager_id app_api INSERT",
			"people.manager_id app_api UPDATE",
			"people.name app_api INSERT",
			"people.name app_api UPDATE",
			"people.organization_id app_api INSERT",
			"people.role app_api INSERT",
			"people.role app_api UPDATE",
			"people.status app_api UPDATE",
			"people.title app_api INSERT",
			"people.title app_api UPDATE",
			"people.updated_at app_api UPDATE",
			"prepare_email_code() app_worker EXECUTE",
			"purge_expired_sign_ins() app_worker EXECUTE",
			"purge_old_audit_events() app_worker EXECUTE",
			"rate_limit_wait() app_api EXECUTE",
			"reporting_paths app_api SELECT",
			"river_job app_api INSERT",
			"river_job app_api SELECT",
			"river_job app_worker DELETE",
			"river_job app_worker INSERT",
			"river_job app_worker SELECT",
			"river_job app_worker UPDATE",
			"river_job.kind app_api UPDATE",
			"river_job_id_seq app_api USAGE",
			"river_job_id_seq app_worker USAGE",
			"river_job_state_in_bitmask() app_api EXECUTE",
			"river_job_state_in_bitmask() app_worker EXECUTE",
			"river_leader app_worker DELETE",
			"river_leader app_worker INSERT",
			"river_leader app_worker SELECT",
			"river_leader app_worker UPDATE",
			"river_queue app_worker DELETE",
			"river_queue app_worker INSERT",
			"river_queue app_worker SELECT",
			"river_queue app_worker UPDATE",
			"security_notice_recipient() app_worker EXECUTE",
			"sign_in_with_email_code() app_api EXECUTE",
			"start_oidc_session() app_auth EXECUTE",
			"start_passkey_session() app_auth EXECUTE",
			"take_oidc_flow() app_auth EXECUTE",
			"take_passkey_registration() app_api EXECUTE",
			"take_passkey_sign_in() app_auth EXECUTE",
			"touch_session() app_api EXECUTE",
		}
		if !slices.Equal(got, want) {
			t.Errorf("privileges = %q, want %q", got, want)
		}
	})

	t.Run("security definer functions pin a safe search_path", func(t *testing.T) {
		// A function that runs with its owner's rights must not find objects through a search_path that a caller
		// could fill, and pg_temp must come last (PostgreSQL docs, "Writing SECURITY DEFINER Functions Safely").
		rows, err := db.Owner.Query(ctx, `
			SELECT p.proname, coalesce(array_to_string(p.proconfig, ';'), '')
			FROM pg_proc p
			WHERE p.pronamespace = 'public'::regnamespace AND p.prosecdef`)
		if err != nil {
			t.Fatal(err)
		}
		type function struct{ name, config string }
		functions, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (function, error) {
			var f function
			err := row.Scan(&f.name, &f.config)
			return f, err
		})
		if err != nil {
			t.Fatal(err)
		}

		if len(functions) == 0 {
			t.Fatal("found no security definer functions")
		}
		for _, f := range functions {
			if f.config != "search_path=pg_catalog, pg_temp" {
				t.Errorf("%s() has settings %q, want search_path=pg_catalog, pg_temp", f.name, f.config)
			}
		}
	})

	t.Run("new functions are not executable by other roles", func(t *testing.T) {
		if _, err := db.Owner.Exec(ctx, "CREATE FUNCTION answer() RETURNS int LANGUAGE sql AS 'SELECT 42'"); err != nil {
			t.Fatal(err)
		}

		var answer int
		err := db.API.QueryRow(ctx, "SELECT answer()").Scan(&answer)
		if err == nil || !strings.Contains(err.Error(), "permission denied for function answer") {
			t.Errorf("app_api calling the function: err = %v, want permission denied", err)
		}
	})

	t.Run("organizations get time-ordered ids", func(t *testing.T) {
		var version int
		err := db.Owner.QueryRow(ctx, "INSERT INTO organizations (name) VALUES ('Example') RETURNING uuid_extract_version(id)").Scan(&version)
		if err != nil {
			t.Fatal(err)
		}
		if version != 7 {
			t.Errorf("id version = %d, want 7", version)
		}
	})

	t.Run("the bootstrap script can run again", func(t *testing.T) {
		code, output, err := db.Container.Exec(ctx, []string{"psql", "-U", "postgres", "-d", "app", "-f", "/docker-entrypoint-initdb.d/bootstrap.sql"})
		if err != nil {
			t.Fatal(err)
		}
		if code != 0 {
			out, _ := io.ReadAll(output)
			t.Fatalf("second bootstrap run exited %d: %s", code, out)
		}

		// Fresh pools, so the roles log in with their passwords again.
		for _, role := range []string{"app_owner", "app_api", "app_auth", "app_worker"} {
			if err := databasetest.Open(t, db.RoleURL(t, role)).Ping(ctx); err != nil {
				t.Errorf("%s cannot log in after the second run: %v", role, err)
			}
		}
	})
}
