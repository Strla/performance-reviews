-- +goose Up
-- Deletes what can no longer sign anyone in: sessions that session_person_id no longer accepts (past their idle
-- or absolute limit, or of a person no longer active), sign-in links that were used or expired, and passkey
-- sign-ins and registrations that expired. Returns how many rows it deleted. A background job runs it as
-- app_worker; it runs with its owner's rights, so the worker needs no rights on these tables.
-- +goose StatementBegin
CREATE FUNCTION purge_expired_sign_ins() RETURNS bigint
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

GRANT EXECUTE ON FUNCTION purge_expired_sign_ins() TO app_worker;

-- +goose Down
DROP FUNCTION purge_expired_sign_ins();
