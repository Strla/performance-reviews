-- +goose Up
-- The grants below name app_auth, which the bootstrap script creates. An install bootstrapped before passkeys
-- has no such role yet; say how to add it rather than fail on the first GRANT. The migrate command logs only
-- the message, so the advice is in it.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = 'app_auth') THEN
        RAISE EXCEPTION 'the database role app_auth does not exist: set APP_DB_AUTH_PASSWORD and run deploy/postgres/bootstrap.sql again, as "Updating an install from before passkeys" in the README shows';
    END IF;
END
$$;
-- +goose StatementEnd

-- The WebAuthn user handle of each person with a passkey: random bytes that tell the browser which account a
-- passkey belongs to. The specification forbids personal data in it, so it is not the person's id or email.
CREATE TABLE passkey_users (
    person_id uuid PRIMARY KEY REFERENCES people (id) ON DELETE CASCADE,
    user_handle bytea NOT NULL,
    CONSTRAINT passkey_users_user_handle_key UNIQUE (user_handle),
    CONSTRAINT passkey_users_user_handle_check CHECK (octet_length(user_handle) BETWEEN 16 AND 64)
);

ALTER TABLE passkey_users ENABLE ROW LEVEL SECURITY;

CREATE POLICY passkey_users_own ON passkey_users
    TO app_api
    USING (person_id = (SELECT current_person_id()))
    WITH CHECK (person_id = (SELECT current_person_id()));

GRANT SELECT, INSERT ON passkey_users TO app_api;

-- Passkeys, as the WebAuthn specification's credential record describes them. flags is the authenticator
-- data's flags byte as the passkey was last used; its backup-eligible bit must never change, so it is stored
-- exactly. The attestation columns keep what registration received, so the passkey can be checked against
-- authenticator metadata later.
CREATE TABLE passkeys (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    person_id uuid NOT NULL REFERENCES passkey_users (person_id) ON DELETE CASCADE,
    name text NOT NULL,
    rp_id text NOT NULL,
    credential_id bytea NOT NULL,
    public_key bytea NOT NULL,
    aaguid uuid NOT NULL,
    sign_count bigint NOT NULL,
    clone_warning boolean NOT NULL DEFAULT false,
    flags smallint NOT NULL,
    synced boolean NOT NULL GENERATED ALWAYS AS ((flags & 16) <> 0) STORED,
    transports text[] NOT NULL,
    attachment text NOT NULL,
    attestation_type text NOT NULL,
    attestation_format text NOT NULL,
    attestation_object bytea NOT NULL,
    attestation_client_data_json bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    -- No credential may be registered twice, for anyone (WebAuthn Level 3, 7.1 step 26).
    CONSTRAINT passkeys_credential_id_key UNIQUE (credential_id),
    CONSTRAINT passkeys_credential_id_check CHECK (octet_length(credential_id) BETWEEN 1 AND 1023),
    CONSTRAINT passkeys_name_check CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    CONSTRAINT passkeys_sign_count_check CHECK (sign_count BETWEEN 0 AND 4294967295),
    CONSTRAINT passkeys_flags_check CHECK (flags BETWEEN 0 AND 255)
);

CREATE INDEX passkeys_person_id_idx ON passkeys (person_id);

-- People see, add and delete their own passkeys, and may change only a passkey's name.
ALTER TABLE passkeys ENABLE ROW LEVEL SECURITY;

CREATE POLICY passkeys_own ON passkeys
    TO app_api
    USING (person_id = (SELECT current_person_id()))
    WITH CHECK (person_id = (SELECT current_person_id()));

GRANT SELECT, INSERT, DELETE ON passkeys TO app_api;
GRANT UPDATE (name) ON passkeys TO app_api;

-- The state of a passkey ceremony between its two requests, as go-webauthn's SessionData: above all the
-- challenge, which makes each response single use. A sign-in ceremony is found by the hash of a token in a
-- short-lived cookie and has no person; a ceremony that adds a passkey is found by the hash of the session
-- that started it. Both last 5 minutes and are deleted when used.
CREATE TABLE passkey_ceremonies (
    token_hash bytea PRIMARY KEY,
    person_id uuid REFERENCES people (id) ON DELETE CASCADE,
    session_data jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL DEFAULT now() + interval '5 minutes',
    CONSTRAINT passkey_ceremonies_token_hash_check CHECK (octet_length(token_hash) = 32)
);

CREATE INDEX passkey_ceremonies_expires_at_idx ON passkey_ceremonies (expires_at);
CREATE INDEX passkey_ceremonies_person_id_idx ON passkey_ceremonies (person_id) WHERE person_id IS NOT NULL;

-- No policies: only the owner, and the functions below, see any row.
ALTER TABLE passkey_ceremonies ENABLE ROW LEVEL SECURITY;

-- What app_auth needs to verify a passkey sign-in: the passkeys of active people with their user handles.
-- The view runs with its owner's rights, so it shows every such passkey to app_auth, and nothing else.
CREATE VIEW passkey_sign_in_keys AS
SELECT k.credential_id, k.public_key, k.aaguid, k.sign_count, k.clone_warning, k.flags, k.transports,
    k.attachment, k.attestation_type, k.attestation_format, u.user_handle
FROM passkeys AS k
JOIN passkey_users AS u ON u.person_id = k.person_id
JOIN people AS p ON p.id = k.person_id
WHERE p.status = 'active';

GRANT SELECT ON passkey_sign_in_keys TO app_auth;

-- Starts a passkey sign-in: stores its state under the hash of the ceremony cookie's token and returns when
-- it expires. Returns no row while 1000 sign-ins are open, so that requests from anyone cannot fill the table;
-- until sign-in has rate limits, that is the bound on what they can do.
-- +goose StatementBegin
CREATE FUNCTION begin_passkey_sign_in(ceremony_hash bytea, data jsonb) RETURNS TABLE (expires_at timestamptz)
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

-- Returns the state of an open passkey sign-in and deletes it, so each one is finished once. Returns no row
-- when there is no such sign-in or it expired.
-- +goose StatementBegin
CREATE FUNCTION take_passkey_sign_in(ceremony_hash bytea) RETURNS TABLE (session_data jsonb)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        DELETE FROM public.passkey_ceremonies AS c
        WHERE c.token_hash = ceremony_hash AND c.person_id IS NULL AND c.expires_at > now()
        RETURNING c.session_data
    $$;
-- +goose StatementEnd

-- Signs in with a passkey the server has verified: records its use and new state, starts a session, ends the
-- session the browser had, if any, and returns the person. Returns no row when the passkey is gone or its
-- person is deactivated. Only app_auth may call it.
-- +goose StatementBegin
CREATE FUNCTION start_passkey_session(credential bytea, new_sign_count bigint, new_clone_warning boolean,
    new_flags smallint, session_hash bytea, previous_session_hash bytea)
    RETURNS TABLE (person_id uuid)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    UPDATE public.passkeys AS k
    SET sign_count = greatest(k.sign_count, new_sign_count),
        clone_warning = k.clone_warning OR new_clone_warning,
        flags = new_flags,
        last_used_at = now()
    FROM public.people AS p
    WHERE k.credential_id = credential
        AND p.id = k.person_id
        AND p.status = 'active'
    RETURNING k.person_id INTO person_id;

    IF NOT FOUND THEN
        RETURN;
    END IF;

    DELETE FROM public.sessions AS s WHERE s.token_hash = previous_session_hash;

    INSERT INTO public.sessions (token_hash, person_id)
    VALUES (session_hash, start_passkey_session.person_id);

    RETURN NEXT;
END
$$;
-- +goose StatementEnd

-- Starts adding a passkey for the current person: stores the ceremony's state under the current session,
-- replacing one the session had started, and returns when it expires. Returns no row without a current person.
-- +goose StatementBegin
CREATE FUNCTION begin_passkey_registration(data jsonb) RETURNS TABLE (expires_at timestamptz)
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    person uuid := public.current_person_id();
BEGIN
    IF person IS NULL THEN
        RETURN;
    END IF;

    DELETE FROM public.passkey_ceremonies AS c WHERE c.expires_at <= now();

    RETURN QUERY
    INSERT INTO public.passkey_ceremonies AS c (token_hash, person_id, session_data)
    VALUES (decode(current_setting('app.session_token_hash'), 'hex'), person, data)
    ON CONFLICT (token_hash) DO UPDATE
    SET person_id = excluded.person_id,
        session_data = excluded.session_data,
        created_at = now(),
        expires_at = now() + interval '5 minutes'
    RETURNING c.expires_at;
END
$$;
-- +goose StatementEnd

-- Returns the state of the passkey the current session started adding and deletes it, so each one is finished
-- once. Returns no row when there is none, it expired, or there is no current person.
-- +goose StatementBegin
CREATE FUNCTION take_passkey_registration() RETURNS TABLE (session_data jsonb)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        DELETE FROM public.passkey_ceremonies AS c
        WHERE c.token_hash = decode(nullif(current_setting('app.session_token_hash', true), ''), 'hex')
            AND c.person_id = public.current_person_id()
            AND c.expires_at > now()
        RETURNING c.session_data
    $$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION begin_passkey_registration(jsonb), take_passkey_registration() TO app_api;
GRANT EXECUTE ON FUNCTION begin_passkey_sign_in(bytea, jsonb), take_passkey_sign_in(bytea),
    start_passkey_session(bytea, bigint, boolean, smallint, bytea, bytea) TO app_auth;

-- +goose Down
DROP FUNCTION take_passkey_registration();
DROP FUNCTION begin_passkey_registration(jsonb);
DROP FUNCTION start_passkey_session(bytea, bigint, boolean, smallint, bytea, bytea);
DROP FUNCTION take_passkey_sign_in(bytea);
DROP FUNCTION begin_passkey_sign_in(bytea, jsonb);
DROP VIEW passkey_sign_in_keys;
DROP TABLE passkey_ceremonies;
DROP TABLE passkeys;
DROP TABLE passkey_users;
