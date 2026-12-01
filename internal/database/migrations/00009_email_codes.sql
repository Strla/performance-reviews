-- +goose Up
-- Rate limits in fixed windows, shared by every instance of the app: how often a key, such as a client address
-- or an email address, was counted in the current window.
CREATE TABLE rate_limits (
    key text NOT NULL,
    window_start timestamptz NOT NULL,
    window_end timestamptz NOT NULL,
    hits integer NOT NULL,
    PRIMARY KEY (key, window_start)
);

CREATE INDEX rate_limits_window_end_idx ON rate_limits (window_end);
ALTER TABLE rate_limits ENABLE ROW LEVEL SECURITY;

-- Counts one hit on limit_key in the current window of window_seconds, aligned to the clock, and returns 0 if
-- that hit is within max_hits, or else the seconds until the window ends.
-- +goose StatementBegin
CREATE FUNCTION hit_rate_limit(limit_key text, window_seconds integer, max_hits integer) RETURNS integer
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        INSERT INTO public.rate_limits AS r (key, window_start, window_end, hits)
        SELECT limit_key, w.window_start, w.window_start + make_interval(secs => window_seconds), 1
        FROM (SELECT date_bin(make_interval(secs => window_seconds), now(), timestamptz '2000-01-01 00:00:00+00')
              AS window_start) AS w
        ON CONFLICT (key, window_start) DO UPDATE SET hits = r.hits + 1
        RETURNING CASE WHEN r.hits <= max_hits THEN 0
                       ELSE ceil(extract(epoch FROM r.window_end - now()))::integer END
    $$;
-- +goose StatementEnd

-- Returns the seconds until the current window ends if limit_key already has max_hits in it, or else 0; it
-- counts nothing.
-- +goose StatementBegin
CREATE FUNCTION rate_limit_wait(limit_key text, window_seconds integer, max_hits integer) RETURNS integer
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT coalesce((
            SELECT ceil(extract(epoch FROM r.window_end - now()))::integer
            FROM public.rate_limits AS r
            WHERE r.key = limit_key
                AND r.window_start = date_bin(make_interval(secs => window_seconds), now(), timestamptz '2000-01-01 00:00:00+00')
                AND r.hits >= max_hits
        ), 0)
    $$;
-- +goose StatementEnd

-- Sign-in codes sent by email. A request is found by the hash of a token in a short-lived cookie, so its code
-- works only in the browser that asked for it. The code itself is never stored: the job that emails it stores
-- an HMAC of it, keyed by the app's APP_SECRET and the request's id, so reading this table is not enough to
-- work a code out. Every request gets a row, whether or not its address belongs to anyone, so the answer to
-- the browser is the same either way; the job sends nothing to an address that is not an active person's.
CREATE TABLE email_codes (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    token_hash bytea NOT NULL UNIQUE,
    email text NOT NULL,
    code_hmac bytea,
    tries integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL DEFAULT now() + interval '10 minutes',
    used_at timestamptz,
    CONSTRAINT email_codes_token_hash_check CHECK (octet_length(token_hash) = 32),
    CONSTRAINT email_codes_code_hmac_check CHECK (octet_length(code_hmac) = 32),
    CONSTRAINT email_codes_email_check CHECK (email <> '' AND octet_length(email) <= 254),
    CONSTRAINT email_codes_tries_check CHECK (tries BETWEEN 0 AND 5)
);

CREATE INDEX email_codes_email_idx ON email_codes (lower(email));
ALTER TABLE email_codes ENABLE ROW LEVEL SECURITY;

-- Starts a sign-in with a code for address, and returns its id for the job that emails the code. An address
-- has one code at a time: a new request replaces the unused ones before it.
-- +goose StatementBegin
CREATE FUNCTION create_email_code(code_token_hash bytea, address text) RETURNS TABLE (id uuid)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        WITH replaced AS (
            DELETE FROM public.email_codes AS c WHERE lower(c.email) = lower(address) AND c.used_at IS NULL
        )
        INSERT INTO public.email_codes (token_hash, email) VALUES (code_token_hash, address)
        RETURNING email_codes.id
    $$;
-- +goose StatementEnd

-- Stores the HMAC of the code the job is about to send and returns the address to send it to: the active
-- person's, as stored. No row when there is nothing to send: the request is used or expired, or its address is
-- no active person's.
-- +goose StatementBegin
CREATE FUNCTION prepare_email_code(code_id uuid, new_code_hmac bytea) RETURNS TABLE (email text)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        UPDATE public.email_codes AS c
        SET code_hmac = new_code_hmac
        FROM public.people AS p
        WHERE c.id = code_id
            AND c.used_at IS NULL
            AND c.expires_at > now()
            AND lower(p.email) = lower(c.email)
            AND p.status = 'active'
        RETURNING p.email
    $$;
-- +goose StatementEnd

-- The id of the request whose cookie the browser holds, while its code can still be tried: sent, unused, not
-- expired and tried fewer than 5 times. The server needs it to compute the HMAC of the code typed.
-- +goose StatementBegin
CREATE FUNCTION email_code_id(code_token_hash bytea) RETURNS TABLE (id uuid)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT c.id
        FROM public.email_codes AS c
        WHERE c.token_hash = code_token_hash
            AND c.code_hmac IS NOT NULL
            AND c.used_at IS NULL
            AND c.expires_at > now()
            AND c.tries < 5
    $$;
-- +goose StatementEnd

-- Tries the HMAC of a typed code against the request whose cookie the browser holds, and returns the outcome:
--   signed-in  the code was right: the request is used up, a session starts with session_hash, and the
--              browser's previous session, if any, ends;
--   wrong      the code was wrong: the try counts, for the request and for its address;
--   expired    the request is unknown, used, expired, tried 5 times, or its person is no longer active;
--   locked     its address had 20 wrong codes today, whichever requests they were for (a new request does not
--              reset that count).
-- +goose StatementBegin
CREATE FUNCTION sign_in_with_email_code(code_token_hash bytea, candidate bytea, session_hash bytea, previous_session_hash bytea)
    RETURNS text
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    code public.email_codes%ROWTYPE;
    person uuid;
    failures text;
BEGIN
    SELECT * INTO code FROM public.email_codes AS c WHERE c.token_hash = code_token_hash FOR UPDATE;
    IF NOT FOUND OR code.used_at IS NOT NULL OR code.expires_at <= now() OR code.code_hmac IS NULL OR code.tries >= 5 THEN
        RETURN 'expired';
    END IF;

    failures := 'email-code-failures:' || encode(sha256(convert_to(lower(code.email), 'UTF8')), 'hex');
    IF public.rate_limit_wait(failures, 86400, 20) > 0 THEN
        RETURN 'locked';
    END IF;

    IF code.code_hmac <> candidate THEN
        UPDATE public.email_codes AS c SET tries = c.tries + 1 WHERE c.id = code.id;
        PERFORM public.hit_rate_limit(failures, 86400, 20);
        RETURN 'wrong';
    END IF;

    UPDATE public.email_codes AS c SET used_at = now() WHERE c.id = code.id;

    SELECT p.id INTO person FROM public.people AS p WHERE lower(p.email) = lower(code.email) AND p.status = 'active';
    IF NOT FOUND THEN
        RETURN 'expired';
    END IF;

    IF previous_session_hash IS NOT NULL THEN
        DELETE FROM public.sessions AS s WHERE s.token_hash = previous_session_hash;
    END IF;
    INSERT INTO public.sessions (token_hash, person_id) VALUES (session_hash, person);

    RETURN 'signed-in';
END
$$;
-- +goose StatementEnd

-- The cleanup also deletes used and expired codes, and rate-limit windows that have ended.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION purge_expired_sign_ins() RETURNS bigint
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        WITH sessions AS (
            DELETE FROM public.sessions AS s
            WHERE public.session_person_id(s.token_hash) IS NULL
            RETURNING 1
        ), links AS (
            DELETE FROM public.one_time_links AS l
            WHERE l.used_at IS NOT NULL OR l.expires_at <= now()
            RETURNING 1
        ), ceremonies AS (
            DELETE FROM public.passkey_ceremonies AS c
            WHERE c.expires_at <= now()
            RETURNING 1
        ), codes AS (
            DELETE FROM public.email_codes AS e
            WHERE e.used_at IS NOT NULL OR e.expires_at <= now()
            RETURNING 1
        ), limits AS (
            DELETE FROM public.rate_limits AS r
            WHERE r.window_end <= now()
            RETURNING 1
        )
        SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM links) + (SELECT count(*) FROM ceremonies)
            + (SELECT count(*) FROM codes) + (SELECT count(*) FROM limits)
    $$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION hit_rate_limit(text, integer, integer), rate_limit_wait(text, integer, integer),
    create_email_code(bytea, text), email_code_id(bytea), sign_in_with_email_code(bytea, bytea, bytea, bytea)
    TO app_api;
GRANT EXECUTE ON FUNCTION prepare_email_code(uuid, bytea) TO app_worker;

-- The request role adds the job that emails a code inside the request's own transaction. River's insert
-- returns the job and, for unique jobs, touches its kind on a conflict; its unique index calls the function.
GRANT SELECT, INSERT ON river_job TO app_api;
GRANT UPDATE (kind) ON river_job TO app_api;
GRANT USAGE ON SEQUENCE river_job_id_seq TO app_api;
GRANT EXECUTE ON FUNCTION river_job_state_in_bitmask(bit, river_job_state) TO app_api;

-- +goose Down
REVOKE EXECUTE ON FUNCTION river_job_state_in_bitmask(bit, river_job_state) FROM app_api;
REVOKE USAGE ON SEQUENCE river_job_id_seq FROM app_api;
REVOKE UPDATE (kind) ON river_job FROM app_api;
REVOKE SELECT, INSERT ON river_job FROM app_api;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION purge_expired_sign_ins() RETURNS bigint
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        WITH sessions AS (
            DELETE FROM public.sessions AS s
            WHERE public.session_person_id(s.token_hash) IS NULL
            RETURNING 1
        ), links AS (
            DELETE FROM public.one_time_links AS l
            WHERE l.used_at IS NOT NULL OR l.expires_at <= now()
            RETURNING 1
        ), ceremonies AS (
            DELETE FROM public.passkey_ceremonies AS c
            WHERE c.expires_at <= now()
            RETURNING 1
        )
        SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM links) + (SELECT count(*) FROM ceremonies)
    $$;
-- +goose StatementEnd

DROP FUNCTION sign_in_with_email_code(bytea, bytea, bytea, bytea);
DROP FUNCTION email_code_id(bytea);
DROP FUNCTION prepare_email_code(uuid, bytea);
DROP FUNCTION create_email_code(bytea, text);
DROP TABLE email_codes;
DROP FUNCTION rate_limit_wait(text, integer, integer);
DROP FUNCTION hit_rate_limit(text, integer, integer);
DROP TABLE rate_limits;
