-- name: HitRateLimit :one
-- Counts a hit on the key in the current window; 0 if it is within the limit, or else the seconds to wait.
SELECT hit_rate_limit(@limit_key, @window_seconds, @max_hits) AS retry_after;

-- name: RateLimitWait :one
-- The seconds to wait if the key has used up its limit in the current window, or else 0; counts nothing.
SELECT rate_limit_wait(@limit_key, @window_seconds, @max_hits) AS retry_after;

-- name: CreateEmailCode :one
-- Starts a sign-in with a code for the address and returns its id; it replaces the address's unused codes.
SELECT create_email_code(@token_hash, @email) AS id;

-- name: PrepareEmailCode :one
-- Stores the HMAC of the code about to be sent and returns the address to send it to; pgx.ErrNoRows when
-- there is nothing to send.
SELECT prepare_email_code(@id, @code_hmac) AS email;

-- name: GetEmailCodeID :one
-- The id of the request a browser's cookie names, while its code can be tried; pgx.ErrNoRows otherwise.
SELECT email_code_id(@token_hash) AS id;

-- name: SignInWithEmailCode :one
-- Tries the HMAC of a typed code; see the function for the outcomes.
SELECT sign_in_with_email_code(@token_hash, @candidate, @session_hash, sqlc.narg(previous_session_hash)) AS outcome;
