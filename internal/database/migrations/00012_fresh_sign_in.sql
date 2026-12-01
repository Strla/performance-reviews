-- +goose Up
-- Whether the current session started within max_age_seconds. Changing how someone signs in, such as adding or
-- deleting a passkey, needs a recent sign-in, so that a session someone else got hold of for a moment cannot add
-- their own passkey (OWASP ASVS 5.0, 7.5.1). Every sign-in starts a new session, so a session's start is when its
-- person last signed in.
-- +goose StatementBegin
CREATE FUNCTION current_session_is_recent(max_age_seconds integer) RETURNS boolean
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT coalesce((
            SELECT s.created_at > now() - make_interval(secs => max_age_seconds)
            FROM public.sessions AS s
            WHERE s.token_hash = decode(nullif(current_setting('app.session_token_hash', true), ''), 'hex')
        ), false)
    $$;
-- +goose StatementEnd

-- The address to tell an active person that how they sign in changed, such as a passkey added or removed
-- (ASVS 5.0, 6.3.7). No row for anyone else.
-- +goose StatementBegin
CREATE FUNCTION security_notice_recipient(person uuid) RETURNS TABLE (email text)
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT p.email FROM public.people AS p WHERE p.id = person AND p.status = 'active'
    $$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION current_session_is_recent(integer) TO app_api;
GRANT EXECUTE ON FUNCTION security_notice_recipient(uuid) TO app_worker;

-- +goose Down
DROP FUNCTION security_notice_recipient(uuid);
DROP FUNCTION current_session_is_recent(integer);
