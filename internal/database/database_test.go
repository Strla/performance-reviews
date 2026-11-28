package database

import (
	"os"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func startPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()

	// Skip without Docker locally, but fail in CI, where a skipped test would look like a pass.
	if os.Getenv("CI") == "" {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}

	ctx := t.Context()

	container, err := postgres.Run(ctx, "postgres:19-alpine",
		postgres.WithDatabase("app"),
		postgres.WithUsername("app"),
		postgres.WithPassword("app"),
		postgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatal(err)
	}

	url, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	pool, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	return pool
}

func tableExists(t *testing.T, pool *pgxpool.Pool, name string) bool {
	t.Helper()

	var exists bool
	if err := pool.QueryRow(t.Context(), "SELECT to_regclass($1) IS NOT NULL", "public."+name).Scan(&exists); err != nil {
		t.Fatal(err)
	}

	return exists
}

func TestMigrateCreatesSchemaAndCanRunTwice(t *testing.T) {
	pool := startPostgres(t)

	for attempt := 1; attempt <= 2; attempt++ {
		if err := Migrate(t.Context(), pool); err != nil {
			t.Fatalf("migrate attempt %d: %v", attempt, err)
		}
	}

	if !tableExists(t, pool, "organizations") {
		t.Fatal("organizations table was not created")
	}
}

func TestMigrateFromSeveralInstancesAtOnce(t *testing.T) {
	pool := startPostgres(t)

	firstRelease := fstest.MapFS{
		"00001_create_first.sql": {Data: []byte("-- +goose Up\nCREATE TABLE first (id int);\n-- +goose Down\nDROP TABLE first;\n")},
	}
	if err := migrate(t.Context(), pool, firstRelease); err != nil {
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
			errs[instance] = migrate(t.Context(), pool, secondRelease)
		})
	}
	wg.Wait()

	for instance, err := range errs {
		if err != nil {
			t.Errorf("instance %d: %v", instance, err)
		}
	}

	if !tableExists(t, pool, "second") {
		t.Fatal("second table was not created")
	}
}
