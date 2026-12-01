-- name: BeginOIDCFlow :one
-- Run as app_auth. Returns pgx.ErrNoRows while too many flows are open.
SELECT begin_oidc_flow(@flow_hash, @data) AS expires_at;

-- name: TakeOIDCFlow :one
-- Run as app_auth. Returns pgx.ErrNoRows when there is no such open flow, or it expired.
SELECT take_oidc_flow(@flow_hash) AS data;

-- name: StartOIDCSession :one
-- Run as app_auth, after the server verified the account with the provider. Returns the outcome that
-- start_oidc_session describes.
SELECT start_oidc_session(@issuer, @subject, @email, @email_trusted, @session_hash, @previous_session_hash) AS outcome;
