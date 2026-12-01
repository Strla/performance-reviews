-- +goose Up
-- People's accounts at the identity provider the app signs in with (single sign-on through OpenID Connect).
-- An account is its issuer and subject, the only claims that identify it for good (OpenID Connect Core 1.0,
-- 5.7); a person has at most one account at each provider. The email is the provider's at the time of linking,
-- kept to show which account it is; the person's own address in people never changes because of it.
CREATE TABLE oidc_identities (
    issuer text NOT NULL,
    subject text NOT NULL,
    person_id uuid NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    email text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (issuer, subject),
    CONSTRAINT oidc_identities_person_issuer_key UNIQUE (person_id, issuer),
    CONSTRAINT oidc_identities_issuer_check CHECK (octet_length(issuer) BETWEEN 1 AND 2048),
    CONSTRAINT oidc_identities_subject_check CHECK (octet_length(subject) BETWEEN 1 AND 255)
);

-- No policies: only the owner, and the functions below, see any row.
ALTER TABLE oidc_identities ENABLE ROW LEVEL SECURITY;

-- Sign-ins with the identity provider in progress, from the start until the provider sends the browser back.
-- A flow is stored under the hash of the browser's token and the flow's state, so each tab can have one, and
-- holds what the provider's answer is checked with and where to go after it. It works once, for 10 minutes.
CREATE TABLE oidc_flows (
    flow_hash bytea PRIMARY KEY,
    data jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL DEFAULT now() + interval '10 minutes',
    CONSTRAINT oidc_flows_flow_hash_check CHECK (octet_length(flow_hash) = 32)
);

CREATE INDEX oidc_flows_expires_at_idx ON oidc_flows (expires_at);
ALTER TABLE oidc_flows ENABLE ROW LEVEL SECURITY;

-- Starts a flow and returns when it expires. Returns no row while 1000 flows are open, so that requests from
-- anyone cannot fill the table.
-- +goose StatementBegin
CREATE FUNCTION begin_oidc_flow(flow_hash bytea, data jsonb) RETURNS TABLE (expires_at timestamptz)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    DELETE FROM public.oidc_flows AS f WHERE f.expires_at <= now();

    IF (SELECT count(*) FROM public.oidc_flows) >= 1000 THEN
        RETURN;
    END IF;

    RETURN QUERY
    INSERT INTO public.oidc_flows AS f (flow_hash, data)
    VALUES (begin_oidc_flow.flow_hash, begin_oidc_flow.data)
    RETURNING f.expires_at;
END
$$;
-- +goose StatementEnd

-- Takes a flow, once, and returns its data while it lasts.
-- +goose StatementBegin
CREATE FUNCTION take_oidc_flow(flow_hash bytea) RETURNS TABLE (data jsonb)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        DELETE FROM public.oidc_flows AS f
        WHERE f.flow_hash = take_oidc_flow.flow_hash AND f.expires_at > now()
        RETURNING f.data
    $$;
-- +goose StatementEnd

-- Starts a session for the account (issuer, subject), which the server has verified with the provider, and ends
-- previous_session_hash's session, if any. Returns:
--   signed-in    the account is linked to an active person, or now is: on its first sign-in it is linked to the
--                active person with its email, compared without regard to case, when email_trusted says the
--                provider vouches that the email is the account holder's;
--   deactivated  the account's person is deactivated;
--   untrusted    the account is not linked, and the provider does not vouch for its email;
--   unknown      the account is not linked, and no active person has its email;
--   taken        the account is not linked, and its email's person is already linked to another account at
--                this provider.
-- +goose StatementBegin
CREATE FUNCTION start_oidc_session(issuer text, subject text, email text, email_trusted boolean, session_hash bytea,
    previous_session_hash bytea)
    RETURNS text
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    person uuid;
BEGIN
    UPDATE public.oidc_identities AS i SET last_used_at = now()
    WHERE i.issuer = start_oidc_session.issuer AND i.subject = start_oidc_session.subject
    RETURNING i.person_id INTO person;

    IF NOT FOUND THEN
        IF NOT email_trusted OR coalesce(email, '') = '' THEN
            RETURN 'untrusted';
        END IF;

        SELECT p.id INTO person FROM public.people AS p
        WHERE lower(p.email) = lower(start_oidc_session.email) AND p.status = 'active';
        IF NOT FOUND THEN
            RETURN 'unknown';
        END IF;

        INSERT INTO public.oidc_identities (issuer, subject, person_id, email)
        VALUES (start_oidc_session.issuer, start_oidc_session.subject, person, start_oidc_session.email)
        ON CONFLICT DO NOTHING;
        IF NOT FOUND THEN
            -- Another sign-in linked the account at the same moment, or the person has another account here.
            SELECT i.person_id INTO person FROM public.oidc_identities AS i
            WHERE i.issuer = start_oidc_session.issuer AND i.subject = start_oidc_session.subject;
            IF NOT FOUND THEN
                RETURN 'taken';
            END IF;
        END IF;
    END IF;

    IF NOT EXISTS (SELECT 1 FROM public.people AS p WHERE p.id = person AND p.status = 'active') THEN
        RETURN 'deactivated';
    END IF;

    IF previous_session_hash IS NOT NULL THEN
        DELETE FROM public.sessions AS s WHERE s.token_hash = previous_session_hash;
    END IF;
    INSERT INTO public.sessions (token_hash, person_id) VALUES (session_hash, person);

    RETURN 'signed-in';
END
$$;
-- +goose StatementEnd

-- The cleanup also deletes expired flows.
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
        ), flows AS (
            DELETE FROM public.oidc_flows AS f
            WHERE f.expires_at <= now()
            RETURNING 1
        )
        SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM links) + (SELECT count(*) FROM ceremonies)
            + (SELECT count(*) FROM codes) + (SELECT count(*) FROM limits) + (SELECT count(*) FROM flows)
    $$;
-- +goose StatementEnd

-- Only the role that starts the sessions of verified sign-ins takes part in a flow.
GRANT EXECUTE ON FUNCTION begin_oidc_flow(bytea, jsonb), take_oidc_flow(bytea),
    start_oidc_session(text, text, text, boolean, bytea, bytea) TO app_auth;

-- +goose Down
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

DROP FUNCTION start_oidc_session(text, text, text, boolean, bytea, bytea);
DROP FUNCTION take_oidc_flow(bytea);
DROP FUNCTION begin_oidc_flow(bytea, jsonb);
DROP TABLE oidc_flows;
DROP TABLE oidc_identities;
