-- +goose Up
-- Departments: a flat list of names that people belong to, for filters and, later, goals.
CREATE TABLE departments (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT departments_organization_id_id_key UNIQUE (organization_id, id),
    CONSTRAINT departments_name_check CHECK (name = btrim(name) AND name <> '' AND char_length(name) <= 200)
);

-- One department per name in an organization, whatever the case of its ASCII letters, as with email addresses.
CREATE UNIQUE INDEX departments_organization_name_key ON departments (organization_id, lower(name COLLATE "C"));

-- A person's job title, department, manager, and when they were deactivated. Managers are not a role: anyone with
-- reports is one. Composite keys keep a person's manager and department in their own organization.
ALTER TABLE people
    ADD COLUMN title text,
    ADD COLUMN department_id uuid,
    ADD COLUMN manager_id uuid,
    ADD COLUMN deactivated_at timestamptz,
    ADD CONSTRAINT people_organization_id_id_key UNIQUE (organization_id, id),
    ADD CONSTRAINT people_title_check CHECK (title = btrim(title) AND title <> '' AND char_length(title) <= 200),
    ADD CONSTRAINT people_department_fkey FOREIGN KEY (organization_id, department_id)
        REFERENCES departments (organization_id, id) ON DELETE SET NULL (department_id),
    ADD CONSTRAINT people_manager_fkey FOREIGN KEY (organization_id, manager_id) REFERENCES people (organization_id, id),
    ADD CONSTRAINT people_manager_not_self CHECK (manager_id <> id);

UPDATE people SET deactivated_at = updated_at WHERE status = 'deactivated';

ALTER TABLE people ADD CONSTRAINT people_deactivated_at_check CHECK ((status = 'deactivated') = (deactivated_at IS NOT NULL));

CREATE INDEX people_manager_id_idx ON people (manager_id) WHERE manager_id IS NOT NULL;
CREATE INDEX people_department_id_idx ON people (department_id) WHERE department_id IS NOT NULL;

-- Every pair of a manager and someone below them, directly (depth 1) or further down, so that "all of X's reports"
-- is one indexed lookup for the app and for row-level security. The triggers below keep it equal to what
-- people.manager_id says; nobody else writes it.
CREATE TABLE reporting_paths (
    organization_id uuid NOT NULL,
    ancestor_id uuid NOT NULL,
    descendant_id uuid NOT NULL,
    depth integer NOT NULL,
    PRIMARY KEY (ancestor_id, descendant_id),
    CONSTRAINT reporting_paths_depth_check CHECK (depth >= 1),
    CONSTRAINT reporting_paths_not_self CHECK (ancestor_id <> descendant_id),
    CONSTRAINT reporting_paths_ancestor_fkey FOREIGN KEY (organization_id, ancestor_id)
        REFERENCES people (organization_id, id) ON DELETE CASCADE,
    CONSTRAINT reporting_paths_descendant_fkey FOREIGN KEY (organization_id, descendant_id)
        REFERENCES people (organization_id, id) ON DELETE CASCADE
);

CREATE INDEX reporting_paths_descendant_id_idx ON reporting_paths (descendant_id);

-- Serializes every change to reporting lines, to who is active and to who is an admin in one organization. The
-- triggers take it; a change made in several statements, such as an import, takes it before the first, so that it
-- never waits for the lock while holding row locks that the holder needs. Advisory locks are re-entrant.
-- +goose StatementBegin
CREATE FUNCTION lock_reporting_lines(organization uuid) RETURNS void
    LANGUAGE sql VOLATILE
    SET search_path = pg_catalog, pg_temp
    AS $$ SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended('reporting_lines:' || organization::text, 0)) $$;
-- +goose StatementEnd

-- Rebuilds the paths of the changed people and of everyone now below them, from people.manager_id, after refusing a
-- change that would make someone report to one of their own reports. It runs once per statement, so it sees the
-- final state of every row the statement changed, in whatever order the rows were written. Each statement in it
-- takes a new snapshot, so it sees what another transaction committed before this one got the lock.
-- +goose StatementBegin
CREATE FUNCTION refresh_reporting_paths(changed uuid[]) RETURNS void
    LANGUAGE plpgsql VOLATILE
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    looping uuid;
    affected uuid[];
BEGIN
    WITH RECURSIVE up (start_id, id) AS (
        SELECT p.id, p.manager_id FROM public.people AS p WHERE p.id = ANY (changed) AND p.manager_id IS NOT NULL
        UNION ALL
        SELECT up.start_id, p.manager_id
        FROM up JOIN public.people AS p ON p.id = up.id
        WHERE p.manager_id IS NOT NULL
    ) CYCLE id SET is_cycle USING path
    SELECT up.start_id INTO looping FROM up WHERE up.is_cycle LIMIT 1;
    IF looping IS NOT NULL THEN
        RAISE EXCEPTION 'a person cannot report to one of their own reports'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'people_manager_cycle',
                  DETAIL = format('Person %s would end up reporting to themself.', looping);
    END IF;

    WITH RECURSIVE down (id) AS (
        SELECT p.id FROM public.people AS p WHERE p.id = ANY (changed)
        UNION
        SELECT p.id FROM public.people AS p JOIN down ON p.manager_id = down.id
    )
    SELECT array_agg(down.id) INTO affected FROM down;

    DELETE FROM public.reporting_paths AS rp WHERE rp.descendant_id = ANY (affected);

    INSERT INTO public.reporting_paths (organization_id, ancestor_id, descendant_id, depth)
    WITH RECURSIVE up (organization_id, descendant_id, ancestor_id, depth) AS (
        SELECT p.organization_id, p.id, p.manager_id, 1
        FROM public.people AS p
        WHERE p.id = ANY (affected) AND p.manager_id IS NOT NULL
        UNION ALL
        SELECT up.organization_id, up.descendant_id, m.manager_id, up.depth + 1
        FROM up JOIN public.people AS m ON m.id = up.ancestor_id
        WHERE m.manager_id IS NOT NULL
    )
    SELECT up.organization_id, up.ancestor_id, up.descendant_id, up.depth FROM up;
END
$$;
-- +goose StatementEnd

-- Refuses an active person reporting to a manager who is not active, among the people given and their reports.
-- Deactivating a manager therefore needs their reports moved first.
-- +goose StatementBegin
CREATE FUNCTION check_active_managers(changed uuid[]) RETURNS void
    LANGUAGE plpgsql VOLATILE
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    offender uuid;
BEGIN
    SELECT p.id INTO offender
    FROM public.people AS p JOIN public.people AS m ON m.id = p.manager_id
    WHERE p.status = 'active' AND m.status <> 'active' AND (p.id = ANY (changed) OR m.id = ANY (changed))
    LIMIT 1;
    IF offender IS NOT NULL THEN
        RAISE EXCEPTION 'an active person must report to an active manager'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'people_manager_active',
                  DETAIL = format('Person %s reports to a manager who is not active.', offender);
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION people_after_insert() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    org uuid;
    changed uuid[];
BEGIN
    SELECT array_agg(n.id) INTO changed FROM new_people AS n WHERE n.manager_id IS NOT NULL;
    IF changed IS NULL THEN
        RETURN NULL;
    END IF;

    FOR org IN SELECT DISTINCT n.organization_id FROM new_people AS n WHERE n.manager_id IS NOT NULL ORDER BY 1 LOOP
        PERFORM public.lock_reporting_lines(org);
    END LOOP;

    PERFORM public.refresh_reporting_paths(changed);
    PERFORM public.check_active_managers(changed);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- Checks every update of people that changes a manager, a status or a role, under the organization's lock, so that
-- two transactions cannot each pass a check that only their combination breaks: a cycle of managers, an active
-- person under a deactivated manager, or an organization without an active admin.
-- +goose StatementBegin
CREATE FUNCTION people_after_update() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
DECLARE
    org uuid;
    changed uuid[];
    moved uuid[];
    without_admin uuid;
BEGIN
    SELECT array_agg(n.id) INTO changed
    FROM new_people AS n JOIN old_people AS o ON o.id = n.id
    WHERE n.manager_id IS DISTINCT FROM o.manager_id OR n.status <> o.status OR n.role <> o.role;
    IF changed IS NULL THEN
        RETURN NULL;
    END IF;

    FOR org IN SELECT DISTINCT n.organization_id FROM new_people AS n WHERE n.id = ANY (changed) ORDER BY 1 LOOP
        PERFORM public.lock_reporting_lines(org);
    END LOOP;

    SELECT array_agg(n.id) INTO moved
    FROM new_people AS n JOIN old_people AS o ON o.id = n.id
    WHERE n.manager_id IS DISTINCT FROM o.manager_id;
    IF moved IS NOT NULL THEN
        PERFORM public.refresh_reporting_paths(moved);
    END IF;

    PERFORM public.check_active_managers(changed);

    -- An organization that loses an active admin must keep another one.
    SELECT DISTINCT o.organization_id INTO without_admin
    FROM old_people AS o JOIN new_people AS n ON n.id = o.id
    WHERE o.role = 'admin' AND o.status = 'active' AND NOT (n.role = 'admin' AND n.status = 'active')
        AND NOT EXISTS (
            SELECT 1 FROM public.people AS a
            WHERE a.organization_id = o.organization_id AND a.role = 'admin' AND a.status = 'active'
        )
    LIMIT 1;
    IF without_admin IS NOT NULL THEN
        RAISE EXCEPTION 'an organization needs at least one active admin'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'people_active_admin',
                  DETAIL = format('Organization %s would have no active admin.', without_admin);
    END IF;

    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- Postgres allows transition tables only on triggers for one event, and none with a column list, so the update
-- trigger runs after every update of people and finds the changes that matter itself.
CREATE TRIGGER people_after_insert
    AFTER INSERT ON people
    REFERENCING NEW TABLE AS new_people
    FOR EACH STATEMENT EXECUTE FUNCTION people_after_insert();

CREATE TRIGGER people_after_update
    AFTER UPDATE ON people
    REFERENCING OLD TABLE AS old_people NEW TABLE AS new_people
    FOR EACH STATEMENT EXECUTE FUNCTION people_after_update();

-- Whether the current person is an active admin, for the policies below. It runs as app_owner, which owns people
-- and so bypasses their policies, which would otherwise call it again.
-- +goose StatementBegin
CREATE FUNCTION current_person_is_admin() RETURNS boolean
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $$
        SELECT EXISTS (
            SELECT 1 FROM public.people AS p
            WHERE p.id = public.current_person_id() AND p.role = 'admin' AND p.status = 'active'
        )
    $$;
-- +goose StatementEnd

-- Admins add and change people; everyone in the organization sees them (people_same_organization). The app checks
-- the same rule first; these policies refuse it again.
CREATE POLICY people_admins_insert ON people
    FOR INSERT TO app_api
    WITH CHECK (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()));

CREATE POLICY people_admins_update ON people
    FOR UPDATE TO app_api
    USING (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()))
    WITH CHECK (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()));

GRANT INSERT (organization_id, email, name, title, department_id, manager_id, role) ON people TO app_api;
GRANT UPDATE (email, name, title, department_id, manager_id, role, status, deactivated_at, updated_at) ON people TO app_api;

ALTER TABLE departments ENABLE ROW LEVEL SECURITY;

CREATE POLICY departments_same_organization ON departments
    FOR SELECT TO app_api
    USING (organization_id = (SELECT current_organization_id()));

CREATE POLICY departments_admins_insert ON departments
    FOR INSERT TO app_api
    WITH CHECK (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()));

CREATE POLICY departments_admins_update ON departments
    FOR UPDATE TO app_api
    USING (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()))
    WITH CHECK (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()));

CREATE POLICY departments_admins_delete ON departments
    FOR DELETE TO app_api
    USING (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()));

GRANT SELECT, DELETE ON departments TO app_api;
GRANT INSERT (organization_id, name), UPDATE (name) ON departments TO app_api;

-- reporting_paths holds only IDs and has no policies of its own: a policy there would make every policy that reads
-- it slower to plan and to run. Writing it is left to the triggers.
GRANT SELECT ON reporting_paths TO app_api;
GRANT EXECUTE ON FUNCTION lock_reporting_lines(uuid) TO app_api;

-- What admins did, append-only: who (a person, the server's command line, or the app itself), what, to which
-- subject, and when. It records IDs, the names of changed fields, and the old and new values of IDs and settings,
-- never names, email addresses or other text that people typed (CNIL, délibération 2021-122: logs should not
-- duplicate the data they are about). Rows keep their IDs after the person they name is gone, so there are no
-- foreign keys to people.
CREATE TABLE audit_events (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    at timestamptz NOT NULL DEFAULT now(),
    actor_type text NOT NULL,
    actor_id uuid,
    action text NOT NULL,
    subject_type text NOT NULL,
    subject_id uuid,
    details jsonb NOT NULL DEFAULT '{}',
    client_ip inet,
    CONSTRAINT audit_events_actor_type_check CHECK (actor_type IN ('person', 'cli', 'system')),
    CONSTRAINT audit_events_actor_check CHECK ((actor_type = 'person') = (actor_id IS NOT NULL)),
    CONSTRAINT audit_events_action_check CHECK (action ~ '^[a-z_]+\.[a-z_]+$'),
    CONSTRAINT audit_events_subject_type_check CHECK (subject_type IN ('organization', 'person', 'department')),
    CONSTRAINT audit_events_details_check CHECK (jsonb_typeof(details) = 'object')
);

CREATE INDEX audit_events_organization_at_idx ON audit_events (organization_id, at DESC, id DESC);
CREATE INDEX audit_events_subject_idx ON audit_events (organization_id, subject_type, subject_id, at DESC);
CREATE INDEX audit_events_actor_idx ON audit_events (organization_id, actor_id, at DESC) WHERE actor_id IS NOT NULL;

-- Nobody changes or deletes an event, not even the owner without first turning these triggers off. ENABLE ALWAYS
-- keeps them on under session_replication_role = replica too.
-- +goose StatementBegin
CREATE FUNCTION refuse_audit_event_change() RETURNS trigger
    LANGUAGE plpgsql
    SET search_path = pg_catalog, pg_temp
    AS $$
BEGIN
    RAISE EXCEPTION 'audit events cannot be changed or deleted' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_events_append_only
    BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION refuse_audit_event_change();

CREATE TRIGGER audit_events_no_truncate
    BEFORE TRUNCATE ON audit_events
    FOR EACH STATEMENT EXECUTE FUNCTION refuse_audit_event_change();

ALTER TABLE audit_events ENABLE ALWAYS TRIGGER audit_events_append_only;
ALTER TABLE audit_events ENABLE ALWAYS TRIGGER audit_events_no_truncate;

-- The app writes events only as the signed-in person, in their organization, so it cannot put words in someone
-- else's mouth; only admins read them.
ALTER TABLE audit_events ENABLE ROW LEVEL SECURITY;

CREATE POLICY audit_events_insert_as_self ON audit_events
    FOR INSERT TO app_api
    WITH CHECK (
        organization_id = (SELECT current_organization_id())
        AND actor_type = 'person' AND actor_id = (SELECT current_person_id())
    );

CREATE POLICY audit_events_admins_read ON audit_events
    FOR SELECT TO app_api
    USING (organization_id = (SELECT current_organization_id()) AND (SELECT current_person_is_admin()));

GRANT SELECT, INSERT ON audit_events TO app_api;
GRANT EXECUTE ON FUNCTION current_person_is_admin() TO app_api;

-- +goose Down
REVOKE EXECUTE ON FUNCTION current_person_is_admin() FROM app_api;
DROP TABLE audit_events;
DROP FUNCTION refuse_audit_event_change();

REVOKE EXECUTE ON FUNCTION lock_reporting_lines(uuid) FROM app_api;
DROP TABLE departments CASCADE;

DROP POLICY people_admins_update ON people;
DROP POLICY people_admins_insert ON people;
REVOKE INSERT (organization_id, email, name, title, department_id, manager_id, role) ON people FROM app_api;
REVOKE UPDATE (email, name, title, department_id, manager_id, role, status, deactivated_at, updated_at) ON people FROM app_api;
DROP FUNCTION current_person_is_admin();

DROP TRIGGER people_after_update ON people;
DROP TRIGGER people_after_insert ON people;
DROP FUNCTION people_after_update();
DROP FUNCTION people_after_insert();
DROP FUNCTION check_active_managers(uuid[]);
DROP FUNCTION refresh_reporting_paths(uuid[]);
DROP FUNCTION lock_reporting_lines(uuid);
DROP TABLE reporting_paths;

DROP INDEX people_department_id_idx;
DROP INDEX people_manager_id_idx;
ALTER TABLE people
    DROP CONSTRAINT people_deactivated_at_check,
    DROP CONSTRAINT people_manager_not_self,
    DROP CONSTRAINT people_manager_fkey,
    DROP COLUMN deactivated_at,
    DROP COLUMN manager_id,
    DROP COLUMN department_id,
    DROP COLUMN title,
    DROP CONSTRAINT people_organization_id_id_key;
