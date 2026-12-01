package database

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// JobQueueSchema is the schema of River's job queue tables, the app's own. River's migrations and its clients
// both name it, so their queries and notifications agree whatever a role's search_path says.
const JobQueueSchema = "public"

// riverVersion is the River migration this release migrates to. A River upgrade that brings new migrations
// adds a goose migration that moves it on.
const riverVersion = 8

// riverGrants give app_worker what River's worker needs: it fetches, completes, retries and cleans up jobs,
// elects a leader among the app's instances, and keeps its queues; the function decides which jobs are unique.
// River's notification and migration tables are left out: on Postgres the worker uses neither.
var riverGrants = []string{
	"GRANT SELECT, INSERT, UPDATE, DELETE ON river_job, river_leader, river_queue TO app_worker",
	"GRANT USAGE ON SEQUENCE river_job_id_seq TO app_worker",
	"GRANT EXECUTE ON FUNCTION river_job_state_in_bitmask(bit, river_job_state) TO app_worker",
}

// riverMigration is goose migration 7: River's job queue, created by River's own migrator, and the grants the
// app's roles need on it. River runs each of its versions in a transaction of its own, so this migration runs
// outside one, behind goose's lock; River skips versions already applied, so a run that failed halfway can run
// again. It runs on pool, the pgx pool behind goose's connection, instead of goose's *sql.DB, so River needs
// no database/sql driver.
func riverMigration(pool *pgxpool.Pool) *goose.Migration {
	return goose.NewGoMigration(7,
		&goose.GoFunc{RunDB: func(ctx context.Context, _ *sql.DB) error {
			if err := migrateRiver(ctx, pool, rivermigrate.DirectionUp, riverVersion); err != nil {
				return err
			}
			for _, grant := range riverGrants {
				if _, err := pool.Exec(ctx, grant); err != nil {
					return fmt.Errorf("grant on River's tables: %w", err)
				}
			}
			return nil
		}},
		// Dropping River's tables drops their grants too.
		&goose.GoFunc{RunDB: func(ctx context.Context, _ *sql.DB) error {
			return migrateRiver(ctx, pool, rivermigrate.DirectionDown, -1)
		}},
	)
}

func migrateRiver(ctx context.Context, pool *pgxpool.Pool, direction rivermigrate.Direction, target int) error {
	migrator, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{
		Schema: JobQueueSchema,
		// goose reports the migration; River's own log of each version would only repeat it.
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return fmt.Errorf("prepare River's migrations: %w", err)
	}

	if _, err := migrator.Migrate(ctx, direction, &rivermigrate.MigrateOpts{TargetVersion: target}); err != nil {
		return fmt.Errorf("migrate River's job queue %s: %w", direction, err)
	}

	return nil
}
