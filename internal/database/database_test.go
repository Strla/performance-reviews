package database

import (
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestMigrateCreatesSchemaAndCanRunTwice(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)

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
	defer pool.Close()

	for attempt := 1; attempt <= 2; attempt++ {
		if err := Migrate(ctx, pool); err != nil {
			t.Fatalf("migrate attempt %d: %v", attempt, err)
		}
	}

	var exists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass('public.organizations') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatal(err)
	}

	if !exists {
		t.Fatal("organizations table was not created")
	}
}
