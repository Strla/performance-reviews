// Package jobs runs the app's background jobs with River, as the app_worker role.
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
)

const (
	// maintenanceQueue holds jobs that keep the database tidy; one at a time is plenty.
	maintenanceQueue = "maintenance"

	// purgeInterval is how often what can no longer sign anyone in is deleted.
	purgeInterval = 15 * time.Minute

	// softStopTimeout is how long running jobs get to finish at shutdown before they are cancelled, inside
	// compose's 20 s stop grace period.
	softStopTimeout = 10 * time.Second
)

// Client works the app's jobs.
type Client = river.Client[pgx.Tx]

// PurgeExpiredSignInsArgs is the job that deletes the sessions, sign-in links and passkey requests that can no
// longer sign anyone in.
type PurgeExpiredSignInsArgs struct{}

// Kind names the job in River's tables.
func (PurgeExpiredSignInsArgs) Kind() string { return "purge_expired_sign_ins" }

// InsertOpts puts the job on the maintenance queue, at most once per interval: a newly elected leader inserts it
// at once, and the app's instances elect one whenever they start.
func (PurgeExpiredSignInsArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: maintenanceQueue, UniqueOpts: river.UniqueOpts{ByPeriod: purgeInterval}}
}

type purgeWorker struct {
	river.WorkerDefaults[PurgeExpiredSignInsArgs]
	queries *db.Queries
	logger  *slog.Logger
}

func (w *purgeWorker) Work(ctx context.Context, _ *river.Job[PurgeExpiredSignInsArgs]) error {
	purged, err := w.queries.PurgeExpiredSignIns(ctx)
	if err != nil {
		return fmt.Errorf("purge expired sign-ins: %w", err)
	}

	if purged > 0 {
		w.logger.InfoContext(ctx, "deleted expired sign-ins", "rows", purged)
	}

	return nil
}

// NewClient returns the client that works the app's jobs on pool, which must connect as app_worker. Start it
// with a context that ends at shutdown: it then takes no more jobs, gives running ones ten seconds, and cancels
// them after that; Stopped is closed once it has stopped.
func NewClient(pool *pgxpool.Pool, logger *slog.Logger) (*Client, error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &purgeWorker{queries: db.New(pool), logger: logger})

	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:  logger,
		Schema:  database.JobQueueSchema,
		Queues:  map[string]river.QueueConfig{maintenanceQueue: {MaxWorkers: 1}},
		Workers: workers,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(purgeInterval),
				func() (river.JobArgs, *river.InsertOpts) { return PurgeExpiredSignInsArgs{}, nil },
				&river.PeriodicJobOpts{ID: "purge_expired_sign_ins", RunOnStart: true}),
		},
		// River's reindexer rebuilds its indexes every night, which only their owner may do. Its tables stay
		// small here: finished jobs are deleted after a day.
		ReindexerSchedule: river.NeverSchedule(),
		SoftStopTimeout:   softStopTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("prepare the job worker: %w", err)
	}

	return client, nil
}
