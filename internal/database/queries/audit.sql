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
