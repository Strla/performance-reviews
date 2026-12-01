-- +goose Up
-- Email addresses are compared by their ASCII letters only, under the C collation. The database's own locale
-- folds some other letters into ASCII ones, such as the Turkish dotted İ into i, so 'admİn@example.com' matched
-- 'admin@example.com': an identity provider vouching for the first could have signed in the second. Under C,
-- lower() changes only A to Z, the same on every machine, so moving the database needs no REINDEX either.
DROP INDEX people_organization_email_key;
CREATE UNIQUE INDEX people_organization_email_key ON people (organization_id, lower(email COLLATE "C"));
DROP INDEX email_codes_email_idx;
CREATE INDEX email_codes_email_idx ON email_codes (lower(email COLLATE "C"));

-- A code request remembers the person it was emailed to, so the code signs in that person even if the address
-- later belongs to someone else.
ALTER TABLE email_codes ADD COLUMN person_id uuid REFERENCES people (id) ON DELETE CASCADE;
CREATE INDEX email_codes_person_id_idx ON email_codes (person_id) WHERE person_id IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION create_email_code(code_token_hash bytea, address text) RETURNS TABLE (id uuid)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        WITH replaced AS (
            DELETE FROM public.email_codes AS c
            WHERE lower(c.email COLLATE "C") = lower(address COLLATE "C") AND c.used_at IS NULL
        )
        INSERT INTO public.email_codes (token_hash, email) VALUES (code_token_hash, address)
        RETURNING email_codes.id
    $$;
-- +goose StatementEnd

-- Stores the HMAC of the code the job is about to send, for every open request, and returns the address to send
-- it to: the active person's, as stored, or '' when the address is no active person's. Every request then gets
-- a code that can be tried, so a wrong code is answered the same whether or not the address belongs to anyone
-- (the job sends nothing in the second case). No row when the request is used or expired.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION prepare_email_code(code_id uuid, new_code_hmac bytea) RETURNS TABLE (email text)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        UPDATE public.email_codes AS c
        SET code_hmac = new_code_hmac,
            person_id = (
                SELECT p.id FROM public.people AS p
                WHERE lower(p.email COLLATE "C") = lower(c.email COLLATE "C") AND p.status = 'active'
            )
        WHERE c.id = code_id
            AND c.used_at IS NULL
            AND c.expires_at > now()
        RETURNING coalesce((SELECT p.email FROM public.people AS p WHERE p.id = c.person_id), '')
    $$;
-- +goose StatementEnd

-- As before, but the code signs in the person it was emailed to, while that person is active.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sign_in_with_email_code(code_token_hash bytea, candidate bytea, session_hash bytea, previous_session_hash bytea)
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

    failures := 'email-code-failures:' || encode(sha256(convert_to(lower(code.email COLLATE "C"), 'UTF8')), 'hex');
    IF public.rate_limit_wait(failures, 86400, 20) > 0 THEN
        RETURN 'locked';
    END IF;

    IF code.code_hmac <> candidate THEN
        UPDATE public.email_codes AS c SET tries = c.tries + 1 WHERE c.id = code.id;
        PERFORM public.hit_rate_limit(failures, 86400, 20);
        RETURN 'wrong';
    END IF;

    UPDATE public.email_codes AS c SET used_at = now() WHERE c.id = code.id;

    SELECT p.id INTO person FROM public.people AS p WHERE p.id = code.person_id AND p.status = 'active';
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

-- As before, comparing addresses under the C collation.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION start_oidc_session(issuer text, subject text, email text, email_trusted boolean, session_hash bytea,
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
        WHERE lower(p.email COLLATE "C") = lower(start_oidc_session.email COLLATE "C") AND p.status = 'active';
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

-- A new setup link replaces the unused ones before it, so at most one works: each start of the server logs a new
-- one while there is no organization, and a restart loop would otherwise leave many valid links in the logs.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION create_setup_link(link_hash bytea) RETURNS TABLE (expires_at timestamptz)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    IF EXISTS (SELECT FROM public.organizations) THEN
        RETURN;
    END IF;

    UPDATE public.one_time_links AS l SET used_at = now() WHERE l.purpose = 'setup' AND l.used_at IS NULL;

    RETURN QUERY
    INSERT INTO public.one_time_links AS l (token_hash, purpose, expires_at)
    VALUES (link_hash, 'setup', now() + interval '1 hour')
    RETURNING l.expires_at;
END
$$;
-- +goose StatementEnd

-- The caps on open passkey sign-ins and single sign-ons are a backstop now that each client has a limit of its
-- own: 10000 open ones, of about 1 kB each.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION begin_passkey_sign_in(ceremony_hash bytea, data jsonb) RETURNS TABLE (expires_at timestamptz)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    DELETE FROM public.passkey_ceremonies AS c WHERE c.expires_at <= now();

    IF (SELECT count(*) FROM public.passkey_ceremonies AS c WHERE c.person_id IS NULL) >= 10000 THEN
        RETURN;
    END IF;

    RETURN QUERY
    INSERT INTO public.passkey_ceremonies AS c (token_hash, session_data)
    VALUES (ceremony_hash, data)
    RETURNING c.expires_at;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION begin_oidc_flow(flow_hash bytea, data jsonb) RETURNS TABLE (expires_at timestamptz)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    DELETE FROM public.oidc_flows AS f WHERE f.expires_at <= now();

    IF (SELECT count(*) FROM public.oidc_flows) >= 10000 THEN
        RETURN;
    END IF;

    RETURN QUERY
    INSERT INTO public.oidc_flows AS f (flow_hash, data)
    VALUES (begin_oidc_flow.flow_hash, begin_oidc_flow.data)
    RETURNING f.expires_at;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION create_setup_link(link_hash bytea) RETURNS TABLE (expires_at timestamptz)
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION begin_passkey_sign_in(ceremony_hash bytea, data jsonb) RETURNS TABLE (expires_at timestamptz)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    DELETE FROM public.passkey_ceremonies AS c WHERE c.expires_at <= now();

    IF (SELECT count(*) FROM public.passkey_ceremonies AS c WHERE c.person_id IS NULL) >= 1000 THEN
        RETURN;
    END IF;

    RETURN QUERY
    INSERT INTO public.passkey_ceremonies AS c (token_hash, session_data)
    VALUES (ceremony_hash, data)
    RETURNING c.expires_at;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION create_email_code(code_token_hash bytea, address text) RETURNS TABLE (id uuid)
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION prepare_email_code(code_id uuid, new_code_hmac bytea) RETURNS TABLE (email text)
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sign_in_with_email_code(code_token_hash bytea, candidate bytea, session_hash bytea, previous_session_hash bytea)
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION begin_oidc_flow(flow_hash bytea, data jsonb) RETURNS TABLE (expires_at timestamptz)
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION start_oidc_session(issuer text, subject text, email text, email_trusted boolean, session_hash bytea,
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

DROP INDEX email_codes_person_id_idx;
ALTER TABLE email_codes DROP COLUMN person_id;
DROP INDEX email_codes_email_idx;
CREATE INDEX email_codes_email_idx ON email_codes (lower(email));
DROP INDEX people_organization_email_key;
CREATE UNIQUE INDEX people_organization_email_key ON people (organization_id, lower(email));
