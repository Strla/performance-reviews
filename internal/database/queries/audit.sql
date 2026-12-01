-- name: RecordAuditEvent :exec
-- Records something the signed-in person did, in their organization.
INSERT INTO audit_events (organization_id, actor_type, actor_id, action, subject_type, subject_id, details, client_ip)
VALUES (
    current_organization_id(), 'person', current_person_id(), @action, @subject_type, sqlc.narg(subject_id),
    @details, sqlc.narg(client_ip)
);

-- name: RecordCommandLineEvent :execrows
-- Records something an admin command on the server's command line did to the person with email, as app_owner.
INSERT INTO audit_events (organization_id, actor_type, action, subject_type, subject_id, details)
SELECT p.organization_id, 'cli', @action, 'person', p.id, @details
FROM people AS p
WHERE lower(p.email COLLATE "C") = lower(sqlc.arg(email)::text COLLATE "C");

-- name: PurgeOldAuditEvents :one
-- Deletes the audit events past their organization's retention and returns how many; app_worker runs it.
SELECT purge_old_audit_events() AS purged;

-- name: ListAuditEvents :many
-- A page of the organization's audit log, newest first, after the event before_at and before_id if given, with
-- the current names of the people and departments involved. Only admins see any (row-level security).
SELECT e.id, e.at, e.actor_type, e.actor_id, a.name AS actor_name, e.action, e.subject_type, e.subject_id,
    sp.name AS subject_person_name, sd.name AS subject_department_name, e.details, e.client_ip
FROM audit_events AS e
LEFT JOIN people AS a ON a.id = e.actor_id
LEFT JOIN people AS sp ON e.subject_type = 'person' AND sp.id = e.subject_id
LEFT JOIN departments AS sd ON e.subject_type = 'department' AND sd.id = e.subject_id
WHERE (sqlc.narg(before_at)::timestamptz IS NULL OR (e.at, e.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
    AND (sqlc.narg(action)::text IS NULL OR e.action = sqlc.narg(action)::text)
    AND (sqlc.narg(person_id)::uuid IS NULL OR e.actor_id = sqlc.narg(person_id)::uuid
        OR (e.subject_type = 'person' AND e.subject_id = sqlc.narg(person_id)::uuid))
ORDER BY e.at DESC, e.id DESC
LIMIT sqlc.arg(page_size)::integer;
