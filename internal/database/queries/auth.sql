-- name: CreateSetupLink :one
-- Returns pgx.ErrNoRows once setup is done.
SELECT create_setup_link(@link_hash) AS expires_at;

-- name: CompleteSetup :one
-- Returns pgx.ErrNoRows when the link is unknown, used or expired, or setup is already done.
SELECT complete_setup(@link_hash, @organization_name, @person_name, @person_email, @session_hash) AS person_id;

-- name: SignInWithLink :one
-- Returns pgx.ErrNoRows when the link is unknown, used or expired, or its person is deactivated.
SELECT consume_login_link(@link_hash, @session_hash) AS person_id;

-- name: TouchSession :one
-- Returns pgx.ErrNoRows when the session is unknown, expired or idle, or its person is deactivated.
SELECT touch_session(@session_hash) AS person_id;

-- name: EndSession :exec
SELECT end_session(@session_hash);

-- name: EndOtherSessions :one
-- Ends the current person's sessions but the current one, and returns how many ended.
SELECT end_other_sessions() AS ended;

-- name: CreateLoginLink :one
-- Run as app_owner by the admin login-link command; app_api has no access to one_time_links. Returns
-- pgx.ErrNoRows when no active person has the email.
INSERT INTO one_time_links (token_hash, purpose, person_id, expires_at)
SELECT @link_hash, 'login', p.id, now() + interval '15 minutes'
FROM people AS p
WHERE lower(p.email COLLATE "C") = lower(sqlc.arg(email)::text COLLATE "C") AND p.status = 'active'
RETURNING expires_at;

-- name: GetMe :one
SELECT p.id, p.name, p.email, p.role, o.name AS organization_name
FROM people AS p
JOIN organizations AS o ON o.id = p.organization_id
WHERE p.id = current_person_id();

-- name: PurgeExpiredSignIns :one
-- Deletes the sessions, sign-in links and passkey requests that can no longer sign anyone in, and returns how
-- many; app_worker runs it.
SELECT purge_expired_sign_ins() AS purged;
