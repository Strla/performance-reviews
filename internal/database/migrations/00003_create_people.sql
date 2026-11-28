-- +goose Up
CREATE TABLE people (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    email text NOT NULL,
    name text NOT NULL,
    role text NOT NULL DEFAULT 'member',
    status text NOT NULL DEFAULT 'active',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT people_email_check CHECK (email = btrim(email) AND email LIKE '_%@_%'),
    CONSTRAINT people_name_check CHECK (btrim(name) <> ''),
    CONSTRAINT people_role_check CHECK (role IN ('admin', 'member')),
    CONSTRAINT people_status_check CHECK (status IN ('active', 'deactivated'))
);

-- One person per email in an organization, whatever the letter case.
CREATE UNIQUE INDEX people_organization_email_key ON people (organization_id, lower(email));

GRANT SELECT, INSERT, UPDATE ON people TO app_api;

-- The person a request runs as, for row-level security policies. A connection that once set
-- app.user_id in a transaction reads it back as '' afterwards, not NULL, hence the nullif.
-- +goose StatementBegin
CREATE FUNCTION current_person_id() RETURNS uuid
    LANGUAGE sql STABLE
    AS $$ SELECT nullif(current_setting('app.user_id', true), '')::uuid $$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION current_person_id() TO app_api, app_worker;

-- +goose Down
DROP FUNCTION current_person_id();
DROP TABLE people;
