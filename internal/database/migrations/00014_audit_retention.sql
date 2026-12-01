-- +goose Up
-- How long the audit log keeps an event: a year by default, between six months and three years, as CNIL's
-- recommendation on logs allows (délibération 2021-122: six months to a year, up to three years for internal
-- control). The log is personal data about the people in it and about those who acted, so it is not kept for ever.
ALTER TABLE organizations
    ADD COLUMN audit_retention_days integer NOT NULL DEFAULT 365,
    ADD CONSTRAINT organizations_audit_retention_days_check CHECK (audit_retention_days BETWEEN 180 AND 1095);

-- Events stay append-only, except that an event past its organization's retention may be deleted, which only the
-- purge below does. Nobody changes an event, and nobody empties the table.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refuse_audit_event_change() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    IF TG_OP = 'DELETE' AND OLD.at < now() - make_interval(days => (
        SELECT o.audit_retention_days FROM public.organizations AS o WHERE o.id = OLD.organization_id
    )) THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'audit events cannot be changed or deleted' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

-- Deletes the events past their organization's retention, records how many in each organization, and returns the
-- total. The background worker runs it once a day.
-- +goose StatementBegin
CREATE FUNCTION purge_old_audit_events() RETURNS integer
    LANGUAGE plpgsql VOLATILE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    total integer := 0;
BEGIN
    WITH purged AS (
        DELETE FROM public.audit_events AS e
        USING public.organizations AS o
        WHERE e.organization_id = o.id AND e.at < now() - make_interval(days => o.audit_retention_days)
        RETURNING e.organization_id
    ),
    counts AS (
        SELECT organization_id, count(*)::integer AS events FROM purged GROUP BY organization_id
    ),
    -- A data-modifying WITH runs once whether or not the query reads it.
    recorded AS (
        INSERT INTO public.audit_events (organization_id, actor_type, action, subject_type, details)
        SELECT c.organization_id, 'system', 'audit_log.purged', 'organization', jsonb_build_object('events', c.events)
        FROM counts AS c
    )
    SELECT coalesce(sum(c.events), 0)::integer INTO total FROM counts AS c;
    RETURN total;
END
$$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION purge_old_audit_events() TO app_worker;

-- +goose Down
REVOKE EXECUTE ON FUNCTION purge_old_audit_events() FROM app_worker;
DROP FUNCTION purge_old_audit_events();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refuse_audit_event_change() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    RAISE EXCEPTION 'audit events cannot be changed or deleted' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

ALTER TABLE organizations
    DROP CONSTRAINT organizations_audit_retention_days_check,
    DROP COLUMN audit_retention_days;
