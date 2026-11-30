-- +goose Up
-- Ends the current person's other sessions and keeps the one the request runs as, as after removing a way to
-- sign in, or when they lost a device. Returns how many ended; none without a current person.
-- +goose StatementBegin
CREATE FUNCTION end_other_sessions() RETURNS TABLE (ended bigint)
    LANGUAGE sql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        WITH ended AS (
            DELETE FROM public.sessions AS s
            WHERE s.person_id = public.current_person_id()
                AND s.token_hash <> decode(nullif(current_setting('app.session_token_hash', true), ''), 'hex')
            RETURNING 1
        )
        SELECT count(*) FROM ended
    $$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION end_other_sessions() TO app_api;

-- Deactivating a person ends what they are signed in with, rather than only refusing it while they are
-- deactivated, so reactivating them later brings back none of it: their sessions, their unused sign-in links
-- and their passkey ceremonies. It runs with its owner's rights, whoever deactivates the person.
-- +goose StatementBegin
CREATE FUNCTION end_sign_ins_of_deactivated_person() RETURNS trigger
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    DELETE FROM public.sessions AS s WHERE s.person_id = NEW.id;
    UPDATE public.one_time_links AS l SET used_at = now() WHERE l.person_id = NEW.id AND l.used_at IS NULL;
    DELETE FROM public.passkey_ceremonies AS c WHERE c.person_id = NEW.id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER people_deactivated
    AFTER UPDATE OF status ON people
    FOR EACH ROW
    WHEN (OLD.status = 'active' AND NEW.status <> 'active')
    EXECUTE FUNCTION end_sign_ins_of_deactivated_person();

-- The API accepts names of up to 200 characters; the database holds that line too.
ALTER TABLE people ADD CONSTRAINT people_name_length_check CHECK (char_length(name) <= 200);
ALTER TABLE organizations ADD CONSTRAINT organizations_name_length_check CHECK (char_length(name) <= 200);

-- +goose Down
ALTER TABLE organizations DROP CONSTRAINT organizations_name_length_check;
ALTER TABLE people DROP CONSTRAINT people_name_length_check;
DROP TRIGGER people_deactivated ON people;
DROP FUNCTION end_sign_ins_of_deactivated_person();
DROP FUNCTION end_other_sessions();
