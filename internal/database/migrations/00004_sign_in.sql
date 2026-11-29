-- +goose Up
-- One organization per install in v1. The index also makes first-admin setup race-free: a second setup
-- waits for the first to commit and then fails with unique_violation, which complete_setup turns into no row
-- (under SERIALIZABLE it would fail with a serialization error instead; the app uses READ COMMITTED).
CREATE UNIQUE INDEX organizations_single_row ON organizations ((true));

ALTER TABLE organizations ADD CONSTRAINT organizations_name_check CHECK (btrim(name) <> '');

-- Sign-in sessions. The cookie holds a random token and only its SHA-256 is stored, so a copy of the
-- database cannot sign anyone in. app_api has no privileges on this table and reaches it only through the
-- functions below, so not even SQL injection can read a token hash or start a session.
CREATE TABLE sessions (
    token_hash bytea PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL DEFAULT now() + interval '30 days',
    CONSTRAINT sessions_token_hash_check CHECK (octet_length(token_hash) = 32)
);

CREATE INDEX sessions_person_id_idx ON sessions (person_id);

-- No policies: only the owner, which bypasses row-level security, sees any row.
ALTER TABLE sessions ENABLE ROW LEVEL SECURITY;

-- Setup and sign-in links, stored the same way as sessions.
CREATE TABLE one_time_links (
    token_hash bytea PRIMARY KEY,
    purpose text NOT NULL,
    person_id uuid REFERENCES people (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    CONSTRAINT one_time_links_token_hash_check CHECK (octet_length(token_hash) = 32),
    CONSTRAINT one_time_links_purpose_check CHECK (purpose IN ('setup', 'login')),
    CONSTRAINT one_time_links_person_check CHECK ((purpose = 'setup') = (person_id IS NULL)),
    CONSTRAINT one_time_links_expiry_check CHECK (expires_at > created_at AND expires_at <= created_at + interval '1 hour')
);

CREATE INDEX one_time_links_person_id_idx ON one_time_links (person_id) WHERE person_id IS NOT NULL;

ALTER TABLE one_time_links ENABLE ROW LEVEL SECURITY;

-- The person a session belongs to, while the session is valid: younger than 30 days (its expires_at), used
-- in the last 7 days, and its person active. Only the functions below call it.
-- +goose StatementBegin
CREATE FUNCTION session_person_id(session_hash bytea) RETURNS uuid
    LANGUAGE sql STABLE
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT s.person_id
        FROM public.sessions AS s
        JOIN public.people AS p ON p.id = s.person_id
        WHERE s.token_hash = session_hash
            AND s.expires_at > now()
            AND s.last_seen_at > now() - interval '7 days'
            AND p.status = 'active'
    $$;
-- +goose StatementEnd

-- The person a request runs as, for row-level security policies: the owner of the session whose token hash
-- the app set for this transaction. The app sets the hash, never a person's id, so a request can only act
-- as the person whose cookie it holds. A connection that once set the hash in a transaction reads it back as
-- '' afterwards, not NULL, hence the nullif.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION current_person_id() RETURNS uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT public.session_person_id(decode(nullif(current_setting('app.session_token_hash', true), ''), 'hex'))
    $$;
-- +goose StatementEnd

-- The organization of the current person. It runs as app_owner, which owns people and so bypasses its
-- policies; that is what keeps the policy on people below from calling itself.
-- +goose StatementBegin
CREATE FUNCTION current_organization_id() RETURNS uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT p.organization_id FROM public.people AS p WHERE p.id = public.current_person_id()
    $$;
-- +goose StatementEnd

-- A signed-in person sees the people and the organization they belong to; with no current person, nothing.
-- Adding and changing people comes with the people milestone, along with who may do it.
ALTER TABLE people ENABLE ROW LEVEL SECURITY;

CREATE POLICY people_same_organization ON people
    FOR SELECT TO app_api
    USING (organization_id = (SELECT current_organization_id()));

REVOKE INSERT, UPDATE ON people FROM app_api;

ALTER TABLE organizations ENABLE ROW LEVEL SECURITY;

CREATE POLICY organizations_own ON organizations
    FOR SELECT TO app_api
    USING (id = (SELECT current_organization_id()));

GRANT SELECT ON organizations TO app_api;

-- Makes a setup link while the install has no organization, and returns when it expires; returns no row
-- once setup is done.
-- +goose StatementBegin
CREATE FUNCTION create_setup_link(link_hash bytea) RETURNS TABLE (expires_at timestamptz)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    IF EXISTS (SELECT FROM public.organizations) THEN
        RETURN;
    END IF;

    RETURN QUERY
    INSERT INTO public.one_time_links AS l (token_hash, purpose, expires_at)
    VALUES (link_hash, 'setup', now() + interval '1 hour')
    RETURNING l.expires_at;
END
$$;
-- +goose StatementEnd

-- Uses a setup link: creates the organization, its first admin and the admin's session, and returns the
-- admin's id. Returns no row when the link is unknown, used or expired, or when another setup has finished
-- or wins a race.
-- +goose StatementBegin
CREATE FUNCTION complete_setup(link_hash bytea, organization_name text, person_name text, person_email text, session_hash bytea)
    RETURNS TABLE (person_id uuid)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    new_organization_id uuid;
BEGIN
    UPDATE public.one_time_links AS l
    SET used_at = now()
    WHERE l.token_hash = link_hash
        AND l.purpose = 'setup'
        AND l.used_at IS NULL
        AND l.expires_at > now();

    IF NOT FOUND OR EXISTS (SELECT FROM public.organizations) THEN
        RETURN;
    END IF;

    -- A concurrent setup that got here first makes this insert wait for it and then fail.
    BEGIN
        INSERT INTO public.organizations AS o (name)
        VALUES (organization_name)
        RETURNING o.id INTO new_organization_id;
    EXCEPTION WHEN unique_violation THEN
        RETURN;
    END;

    INSERT INTO public.people AS p (organization_id, email, name, role)
    VALUES (new_organization_id, person_email, person_name, 'admin')
    RETURNING p.id INTO person_id;

    INSERT INTO public.sessions (token_hash, person_id)
    VALUES (session_hash, complete_setup.person_id);

    RETURN NEXT;
END
$$;
-- +goose StatementEnd

-- Uses a sign-in link, starts a session and returns the person it signs in. Returns no row when the link is
-- unknown, used or expired, or its person is deactivated. The link also ends the person's other links and
-- sessions: it is how someone who lost access gets back in, so whoever had access before is signed out.
-- +goose StatementBegin
CREATE FUNCTION consume_login_link(link_hash bytea, session_hash bytea) RETURNS TABLE (person_id uuid)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    UPDATE public.one_time_links AS l
    SET used_at = now()
    FROM public.people AS p
    WHERE l.token_hash = link_hash
        AND l.purpose = 'login'
        AND l.used_at IS NULL
        AND l.expires_at > now()
        AND p.id = l.person_id
        AND p.status = 'active'
    RETURNING l.person_id INTO person_id;

    IF NOT FOUND THEN
        RETURN;
    END IF;

    UPDATE public.one_time_links AS l
    SET used_at = now()
    WHERE l.person_id = consume_login_link.person_id AND l.used_at IS NULL;

    DELETE FROM public.sessions AS s WHERE s.person_id = consume_login_link.person_id;

    INSERT INTO public.sessions (token_hash, person_id)
    VALUES (session_hash, consume_login_link.person_id);

    RETURN NEXT;
END
$$;
-- +goose StatementEnd

-- Returns the person of a valid session, and records that the session was used, at most every 5 minutes so
-- that reads stay reads. Returns no row for an unknown, expired or idle session.
-- +goose StatementBegin
CREATE FUNCTION touch_session(session_hash bytea) RETURNS TABLE (person_id uuid)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    person_id := public.session_person_id(session_hash);
    IF person_id IS NULL THEN
        RETURN;
    END IF;

    UPDATE public.sessions AS s
    SET last_seen_at = now()
    WHERE s.token_hash = session_hash AND s.last_seen_at < now() - interval '5 minutes';

    RETURN NEXT;
END
$$;
-- +goose StatementEnd

-- Ends a session; does nothing when there is no such session.
-- +goose StatementBegin
CREATE FUNCTION end_session(session_hash bytea) RETURNS void
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        DELETE FROM public.sessions AS s WHERE s.token_hash = session_hash
    $$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION current_organization_id(), create_setup_link(bytea),
    complete_setup(bytea, text, text, text, bytea), consume_login_link(bytea, bytea), touch_session(bytea),
    end_session(bytea) TO app_api;

-- +goose Down
DROP FUNCTION end_session(bytea);
DROP FUNCTION touch_session(bytea);
DROP FUNCTION consume_login_link(bytea, bytea);
DROP FUNCTION complete_setup(bytea, text, text, text, bytea);
DROP FUNCTION create_setup_link(bytea);

REVOKE SELECT ON organizations FROM app_api;
DROP POLICY organizations_own ON organizations;
ALTER TABLE organizations DISABLE ROW LEVEL SECURITY;

GRANT INSERT, UPDATE ON people TO app_api;
DROP POLICY people_same_organization ON people;
ALTER TABLE people DISABLE ROW LEVEL SECURITY;

DROP FUNCTION current_organization_id();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION current_person_id() RETURNS uuid
    LANGUAGE sql STABLE SECURITY INVOKER
    AS $$ SELECT nullif(current_setting('app.user_id', true), '')::uuid $$;
-- +goose StatementEnd

DROP FUNCTION session_person_id(bytea);
DROP TABLE one_time_links;
DROP TABLE sessions;
ALTER TABLE organizations DROP CONSTRAINT organizations_name_check;
DROP INDEX organizations_single_row;
