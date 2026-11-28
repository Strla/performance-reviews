-- +goose Up
-- Functions are not executable by everyone; each migration grants what a role needs.
ALTER DEFAULT PRIVILEGES FOR ROLE app_owner REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;

ALTER TABLE organizations ALTER COLUMN id SET DEFAULT uuidv7();

-- The server checks at startup that no migration is pending.
GRANT SELECT ON goose_db_version TO app_api;

-- +goose Down
REVOKE SELECT ON goose_db_version FROM app_api;

ALTER TABLE organizations ALTER COLUMN id SET DEFAULT gen_random_uuid();

ALTER DEFAULT PRIVILEGES FOR ROLE app_owner GRANT EXECUTE ON FUNCTIONS TO PUBLIC;
