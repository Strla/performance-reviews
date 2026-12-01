package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/policy"
)

// auditPageSize is how many events a page of the audit log has.
const auditPageSize = 50

// maxJobError is how much of a failed job's last error the status shows.
const maxJobError = 300

// About is what the admins' status page says about this server, besides what it asks the database.
type About struct {
	// Version is the app's version, the commit it was built from.
	Version string
	// StartedAt is when the server started.
	StartedAt time.Time
	// SchemaVersion is the last migration this release has.
	SchemaVersion int64
	// Email is how the server sends email; nil when it sends none.
	Email *EmailAbout
}

// EmailAbout is the mail server the app sends through, without its password.
type EmailAbout struct {
	Host string
	Port int
	From string
}

// ListAuditEvents returns a page of the organization's audit log, newest first, for an admin.
func (s *Server) ListAuditEvents(ctx context.Context, request ListAuditEventsRequestObject) (ListAuditEventsResponseObject, error) {
	params := db.ListAuditEventsParams{Action: request.Params.Action, PersonID: request.Params.Person, PageSize: auditPageSize + 1}
	if request.Params.Before != nil {
		at, id, ok := parseAuditCursor(*request.Params.Before)
		if !ok {
			return ListAuditEvents400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, "before is not the next of a page."))}, nil
		}
		params.BeforeAt, params.BeforeID = &at, &id
	}

	var page AuditEventPage
	err := s.withActor(ctx, pgx.ReadOnly, func(q *db.Queries, _ pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ReadAuditLog) {
			return notAdmin()
		}

		rows, err := q.ListAuditEvents(ctx, params)
		if err != nil {
			return err
		}
		if len(rows) > auditPageSize {
			last := rows[auditPageSize-1]
			page.Next = new(auditCursor(last.At, last.ID))
			rows = rows[:auditPageSize]
		}

		page.Events = make([]AuditEvent, len(rows))
		for i, row := range rows {
			if page.Events[i], err = toAuditEvent(row); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errSessionEnded) {
		return ListAuditEvents401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if r := refusalOf(err); r != nil && r.status == http.StatusForbidden {
		return ListAuditEvents403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list audit events: %w", err)
	}

	return ListAuditEvents200JSONResponse(page), nil
}

// auditCursor names the place after an event in the log: its time and ID, which order the log together.
func auditCursor(at time.Time, id uuid.UUID) string {
	return at.UTC().Format(time.RFC3339Nano) + "_" + id.String()
}

func parseAuditCursor(cursor string) (time.Time, uuid.UUID, bool) {
	when, id, found := strings.Cut(cursor, "_")
	if !found {
		return time.Time{}, uuid.UUID{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, when)
	if err != nil {
		return time.Time{}, uuid.UUID{}, false
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return time.Time{}, uuid.UUID{}, false
	}
	return at, parsed, true
}

func toAuditEvent(row db.ListAuditEventsRow) (AuditEvent, error) {
	event := AuditEvent{
		Id:          row.ID,
		At:          row.At,
		ActorType:   AuditEventActorType(row.ActorType),
		ActorId:     row.ActorID,
		ActorName:   row.ActorName,
		Action:      row.Action,
		SubjectType: AuditEventSubjectType(row.SubjectType),
		SubjectId:   row.SubjectID,
		SubjectName: row.SubjectPersonName,
	}
	if event.SubjectName == nil {
		event.SubjectName = row.SubjectDepartmentName
	}
	if row.ClientIp != nil {
		event.ClientIp = new(row.ClientIp.String())
	}
	if err := json.Unmarshal(row.Details, &event.Details); err != nil {
		return AuditEvent{}, fmt.Errorf("read the details of event %s: %w", row.ID, err)
	}
	return event, nil
}

// GetStatus says how the server, its database, email and background jobs are doing, for an admin.
func (s *Server) GetStatus(ctx context.Context, _ GetStatusRequestObject) (GetStatusResponseObject, error) {
	var status Status
	status.Version, status.StartedAt = s.about.Version, s.about.StartedAt
	status.Database.ExpectedSchemaVersion = s.about.SchemaVersion
	if email := s.about.Email; email != nil {
		status.Email.Configured = true
		status.Email.Host, status.Email.Port, status.Email.From = &email.Host, &email.Port, &email.From
	}
	if s.singleSignOn != nil {
		status.SingleSignOn.Configured = true
		status.SingleSignOn.Name, status.SingleSignOn.Issuer = new(s.singleSignOn.Name()), new(s.singleSignOn.Issuer())
	}

	err := s.withActor(ctx, pgx.ReadOnly, func(_ *db.Queries, tx pgx.Tx, actor policy.Actor) error {
		if !actor.May(policy.ReadStatus) {
			return notAdmin()
		}
		return readStatus(ctx, tx, &status)
	})
	if errors.Is(err, errSessionEnded) {
		return GetStatus401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if r := refusalOf(err); r != nil && r.status == http.StatusForbidden {
		return GetStatus403ApplicationProblemPlusJSONResponse{NotAdminApplicationProblemPlusJSONResponse(r.problem)}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the status: %w", err)
	}

	return GetStatus200JSONResponse(status), nil
}

// readStatus asks the database what the status shows. River's tables and goose's are not in the schema sqlc
// reads, so these queries are written here.
func readStatus(ctx context.Context, tx pgx.Tx, status *Status) error {
	err := tx.QueryRow(ctx, `
		SELECT current_setting('server_version'), (SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied),
			(SELECT audit_retention_days FROM organizations)`).
		Scan(&status.Database.ServerVersion, &status.Database.SchemaVersion, &status.AuditRetentionDays)
	if err != nil {
		return fmt.Errorf("read the database's version: %w", err)
	}

	err = tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'active'), count(*) FILTER (WHERE status <> 'active'),
			count(*) FILTER (WHERE status = 'active' AND role = 'admin')
		FROM people`).Scan(&status.People.Active, &status.People.Deactivated, &status.People.Admins)
	if err != nil {
		return fmt.Errorf("count the people: %w", err)
	}

	var oldest *int
	err = tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'available'), count(*) FILTER (WHERE state = 'running'),
			count(*) FILTER (WHERE state = 'retryable'), count(*) FILTER (WHERE state = 'scheduled'),
			count(*) FILTER (WHERE state = 'discarded'),
			extract(epoch FROM now() - min(scheduled_at) FILTER (WHERE state = 'available'))::integer
		FROM river_job`).
		Scan(&status.Jobs.Available, &status.Jobs.Running, &status.Jobs.Retryable, &status.Jobs.Scheduled, &status.Jobs.Discarded, &oldest)
	if err != nil {
		return fmt.Errorf("count the jobs: %w", err)
	}
	status.Jobs.OldestWaitingSeconds = oldest

	// A job's arguments may hold an address, and River keeps them in plain text, so only its kind and last error
	// are shown.
	rows, err := tx.Query(ctx, `
		SELECT kind, attempt, max_attempts, coalesce(finalized_at, attempted_at, created_at),
			coalesce(errors[array_length(errors, 1)]->>'error', ''), state = 'discarded'
		FROM river_job
		WHERE state IN ('retryable', 'discarded')
		ORDER BY id DESC
		LIMIT 10`)
	if err != nil {
		return fmt.Errorf("list failed jobs: %w", err)
	}
	failures, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (JobFailure, error) {
		var failure JobFailure
		var discarded bool
		err := row.Scan(&failure.Kind, &failure.Attempt, &failure.MaxAttempts, &failure.At, &failure.Error, &discarded)
		failure.Discarded = &discarded
		failure.Error = shorten(failure.Error, maxJobError)
		return failure, err
	})
	if err != nil {
		return fmt.Errorf("list failed jobs: %w", err)
	}
	status.Jobs.RecentFailures = failures
	return nil
}

// shorten cuts text to at most limit characters, ending in "…" when it cut.
func shorten(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit-1]) + "…"
}
