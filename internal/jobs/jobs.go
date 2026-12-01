// Package jobs runs the app's background jobs with River, as the app_worker role.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/mail"
)

const (
	// maintenanceQueue holds jobs that keep the database tidy; one at a time is plenty.
	maintenanceQueue = "maintenance"

	// emailQueue holds the jobs that send email, a few at a time.
	emailQueue = "email"

	// emailAttempts bounds the tries at sending one sign-in code: River waits 1, 16, 81 and 256 seconds
	// between them, so the last one comes about 6 minutes in, while the code still works.
	emailAttempts = 5

	// emailTimeout bounds one try at sending an email.
	emailTimeout = 30 * time.Second

	// purgeInterval is how often what can no longer sign anyone in is deleted.
	purgeInterval = 15 * time.Minute
	// auditPurgeInterval is how often audit events past their retention are deleted.
	auditPurgeInterval = 24 * time.Hour

	// softStopTimeout is how long running jobs get to finish at shutdown before they are cancelled, inside
	// compose's 20 s stop grace period.
	softStopTimeout = 10 * time.Second
)

// Client works the app's jobs.
type Client = river.Client[pgx.Tx]

// PurgeExpiredSignInsArgs is the job that deletes what can no longer sign anyone in: ended sessions, used or
// expired sign-in links, passkey requests, email codes and single sign-ons, and rate-limit counts whose window
// has ended.
type PurgeExpiredSignInsArgs struct{}

// Kind names the job in River's tables.
func (PurgeExpiredSignInsArgs) Kind() string { return "purge_expired_sign_ins" }

// InsertOpts puts the job on the maintenance queue, at most once per interval: a newly elected leader inserts it
// at once, and the app's instances elect one whenever they start.
func (PurgeExpiredSignInsArgs) InsertOpts() river.InsertOpts {
	// A failed run is tried again twice; the next periodic run comes within 15 minutes anyway.
	return river.InsertOpts{Queue: maintenanceQueue, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByPeriod: purgeInterval}}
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

// PurgeOldAuditEventsArgs is the job that deletes the audit events past their organization's retention, a year by
// default, and records how many it deleted.
type PurgeOldAuditEventsArgs struct{}

// Kind names the job in River's tables.
func (PurgeOldAuditEventsArgs) Kind() string { return "purge_old_audit_events" }

// InsertOpts puts the job on the maintenance queue, at most once a day.
func (PurgeOldAuditEventsArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: maintenanceQueue, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByPeriod: auditPurgeInterval}}
}

type auditPurgeWorker struct {
	river.WorkerDefaults[PurgeOldAuditEventsArgs]
	queries *db.Queries
	logger  *slog.Logger
}

func (w *auditPurgeWorker) Work(ctx context.Context, _ *river.Job[PurgeOldAuditEventsArgs]) error {
	purged, err := w.queries.PurgeOldAuditEvents(ctx)
	if err != nil {
		return fmt.Errorf("purge old audit events: %w", err)
	}

	if purged > 0 {
		w.logger.InfoContext(ctx, "deleted audit events past their retention", "events", purged)
	}

	return nil
}

// Mailer sends email.
type Mailer interface {
	Send(ctx context.Context, message mail.Message) error
}

// SendSignInCodeArgs is the job that emails a sign-in code. It holds only the request's id: River keeps a job's
// arguments in plain text, and the code exists only in the job's memory and in the email.
type SendSignInCodeArgs struct {
	CodeID uuid.UUID `json:"code_id"`
}

// Kind names the job in River's tables.
func (SendSignInCodeArgs) Kind() string { return "send_sign_in_code" }

// InsertOpts puts the job on the email queue, and gives up when the code would have expired anyway.
func (SendSignInCodeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: emailQueue, MaxAttempts: emailAttempts}
}

type signInCodeWorker struct {
	river.WorkerDefaults[SendSignInCodeArgs]
	queries *db.Queries
	mail    Mailer
	secret  []byte
	appURL  *url.URL
	logger  *slog.Logger
}

func (w *signInCodeWorker) Timeout(*river.Job[SendSignInCodeArgs]) time.Duration { return emailTimeout }

// Work makes a new code for each try and stores its HMAC, for every open request, so that a wrong code is
// answered alike whether or not the address belongs to anyone. It emails the code only when the address is an
// active person's; otherwise it sends nothing, which the browser cannot tell apart. Errors keep the address out
// of what River stores; the log has the details.
func (w *signInCodeWorker) Work(ctx context.Context, job *river.Job[SendSignInCodeArgs]) error {
	if w.mail == nil {
		return river.JobCancel(errors.New("email is not set up"))
	}

	code := auth.NewSignInCode()
	to, err := w.queries.PrepareEmailCode(ctx, db.PrepareEmailCodeParams{
		ID:       job.Args.CodeID,
		CodeHmac: auth.SignInCodeHMAC(w.secret, job.Args.CodeID, code),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The request was used or expired before the job ran.
		return nil
	}
	if err != nil {
		return fmt.Errorf("prepare the sign-in code: %w", err)
	}
	if to == "" {
		// No active person has the address: the code can be tried but goes nowhere.
		return nil
	}

	if err := w.mail.Send(ctx, mail.SignInCode(to, code, w.appURL)); err != nil {
		w.logger.WarnContext(ctx, "sending a sign-in code failed", "job_id", job.ID, "attempt", job.Attempt, "error", err)
		if mail.IsTemporary(err) {
			return errors.New("the mail server could not be reached or refused the email for now")
		}
		return river.JobCancel(errors.New("the mail server refused the email"))
	}

	return nil
}

// The changes to how someone signs in, or to what they may do, that a security notice tells them about.
const (
	PasskeyAdded   = "passkey-added"
	PasskeyRemoved = "passkey-removed"
	// EmailChanged is an admin changing the address a person signs in with; the notice goes to the old address.
	EmailChanged = "email-changed"
	// MadeAdmin is a person becoming an admin.
	MadeAdmin = "made-admin"
)

// SendSecurityNoticeArgs is the job that tells a person that how they sign in, or what they may do, changed, so
// that someone who did not expect the change hears of it.
type SendSecurityNoticeArgs struct {
	PersonID uuid.UUID `json:"person_id"`
	// Change is one of the changes above.
	Change string `json:"change"`
	// PasskeyName names the passkey that was added or removed.
	PasskeyName string `json:"passkey_name,omitempty"`
	// OldEmail is the address the person signed in with before an EmailChanged, where its notice goes. It is the
	// one address a job holds, and River deletes the job a day after it finished.
	OldEmail string    `json:"old_email,omitempty"`
	At       time.Time `json:"at"`
}

// Kind names the job in River's tables.
func (SendSecurityNoticeArgs) Kind() string { return "send_security_notice" }

// InsertOpts puts the job on the email queue.
func (SendSecurityNoticeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: emailQueue, MaxAttempts: emailAttempts}
}

type securityNoticeWorker struct {
	river.WorkerDefaults[SendSecurityNoticeArgs]
	queries *db.Queries
	mail    Mailer
	appURL  *url.URL
	logger  *slog.Logger
}

func (w *securityNoticeWorker) Timeout(*river.Job[SendSecurityNoticeArgs]) time.Duration {
	return emailTimeout
}

// Work emails the notice to the person, while they are active: to their old address after an EmailChanged.
func (w *securityNoticeWorker) Work(ctx context.Context, job *river.Job[SendSecurityNoticeArgs]) error {
	if w.mail == nil {
		return river.JobCancel(errors.New("email is not set up"))
	}

	to, err := w.queries.SecurityNoticeRecipient(ctx, job.Args.PersonID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the notice's recipient: %w", err)
	}

	var message mail.Message
	switch job.Args.Change {
	case PasskeyAdded, PasskeyRemoved:
		message = mail.PasskeyNotice(to, job.Args.Change == PasskeyAdded, job.Args.PasskeyName, job.Args.At, w.appURL)
	case EmailChanged:
		message = mail.EmailChangedNotice(job.Args.OldEmail, job.Args.At, w.appURL)
	case MadeAdmin:
		message = mail.AdminNotice(to, job.Args.At, w.appURL)
	default:
		return river.JobCancel(fmt.Errorf("unknown change %q", job.Args.Change))
	}

	if err := w.mail.Send(ctx, message); err != nil {
		w.logger.WarnContext(ctx, "sending a security notice failed", "job_id", job.ID, "attempt", job.Attempt, "error", err)
		if mail.IsTemporary(err) {
			return errors.New("the mail server could not be reached or refused the email for now")
		}
		return river.JobCancel(errors.New("the mail server refused the email"))
	}

	return nil
}

// Config is what the worker works with.
type Config struct {
	// Pool connects as app_worker.
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	// Mail sends email; nil when SMTP is not set up, and then no code is sent.
	Mail Mailer
	// Secret keys the HMACs of sign-in codes; see config.ParseAppSecret.
	Secret []byte
	// AppURL is the address the email tells people to sign in at.
	AppURL *url.URL
}

// NewClient returns the client that works the app's jobs. Start it with a context that ends at shutdown: it
// then takes no more jobs, gives running ones ten seconds, and cancels them after that; Stopped is closed once
// it has stopped.
func NewClient(config Config) (*Client, error) {
	queries := db.New(config.Pool)
	workers := river.NewWorkers()
	river.AddWorker(workers, &purgeWorker{queries: queries, logger: config.Logger})
	river.AddWorker(workers, &auditPurgeWorker{queries: queries, logger: config.Logger})
	river.AddWorker(workers, &signInCodeWorker{queries: queries, mail: config.Mail, secret: config.Secret, appURL: config.AppURL, logger: config.Logger})
	river.AddWorker(workers, &securityNoticeWorker{queries: queries, mail: config.Mail, appURL: config.AppURL, logger: config.Logger})

	client, err := river.NewClient(riverpgxv5.New(config.Pool), &river.Config{
		Logger: config.Logger,
		Schema: database.JobQueueSchema,
		Queues: map[string]river.QueueConfig{
			maintenanceQueue: {MaxWorkers: 1},
			emailQueue:       {MaxWorkers: 5},
		},
		Workers: workers,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(purgeInterval),
				func() (river.JobArgs, *river.InsertOpts) { return PurgeExpiredSignInsArgs{}, nil },
				&river.PeriodicJobOpts{ID: "purge_expired_sign_ins", RunOnStart: true}),
			river.NewPeriodicJob(river.PeriodicInterval(auditPurgeInterval),
				func() (river.JobArgs, *river.InsertOpts) { return PurgeOldAuditEventsArgs{}, nil },
				&river.PeriodicJobOpts{ID: "purge_old_audit_events", RunOnStart: true}),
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

// NewInserter returns a client that only adds jobs, inside a transaction of the caller's, as the role that
// transaction runs as; it works no jobs and needs no pool of its own.
func NewInserter() (*Client, error) {
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{Schema: database.JobQueueSchema})
	if err != nil {
		return nil, fmt.Errorf("prepare the job inserter: %w", err)
	}

	return client, nil
}
