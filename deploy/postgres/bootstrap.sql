-- Creates the app's database roles. Run it once per install, connected to the app's database,
-- as the role that owns that database: the superuser in docker compose, where this file runs from
-- /docker-entrypoint-initdb.d on an empty volume, or the admin of a managed Postgres (CREATEROLE,
-- no superuser needed) after CREATE DATABASE app. It needs PostgreSQL 18 or newer and psql 15 or
-- newer, and reads the passwords from APP_DB_OWNER_PASSWORD, APP_DB_API_PASSWORD, APP_DB_AUTH_PASSWORD
-- and APP_DB_WORKER_PASSWORD; the README shows how to keep them off the command line.
--
-- Running it again is safe and sets the passwords again. The passwords travel as plain SQL, so a server
-- that logs statements (log_statement = ddl or all) or a failed run can write them to the server log. With
-- log_statement = all the server also logs every query's parameters, among them the session token hashes
-- that requests run as, so treat such a log like the database itself.
--
--   app_owner   owns the tables and runs migrations
--   app_api     serves requests: only the rows and columns each migration grants
--   app_auth    starts the session of a passkey sign-in that the server has verified; app_api cannot,
--               so not even SQL injection through app_api can sign in as someone else
--   app_worker  runs background jobs (used from the job-queue milestone on)

\set ON_ERROR_STOP on
\getenv owner_password APP_DB_OWNER_PASSWORD
\getenv api_password APP_DB_API_PASSWORD
\getenv auth_password APP_DB_AUTH_PASSWORD
\getenv worker_password APP_DB_WORKER_PASSWORD

-- All or nothing: a failed run must not leave half-made roles behind.
BEGIN;

SELECT format('CREATE ROLE %I', role) FROM unnest(ARRAY['app_owner', 'app_api', 'app_auth', 'app_worker']) AS role
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = role) \gexec

-- New roles are NOSUPERUSER NOREPLICATION NOBYPASSRLS by default. A managed admin may not even
-- restate those attributes, so the app checks them at startup instead.
ALTER ROLE app_owner  LOGIN NOCREATEDB NOCREATEROLE PASSWORD :'owner_password';
ALTER ROLE app_api    LOGIN NOCREATEDB NOCREATEROLE PASSWORD :'api_password';
ALTER ROLE app_auth   LOGIN NOCREATEDB NOCREATEROLE PASSWORD :'auth_password';
ALTER ROLE app_worker LOGIN NOCREATEDB NOCREATEROLE PASSWORD :'worker_password';

-- Only these roles and the database owner may connect, and none of these roles may create temporary
-- tables. Revoking from PUBLIC does not limit the database owner or a superuser.
SELECT format('REVOKE ALL ON DATABASE %I FROM PUBLIC', current_database()) \gexec
SELECT format('GRANT CONNECT, CREATE ON DATABASE %I TO app_owner', current_database()) \gexec
SELECT format('GRANT CONNECT ON DATABASE %I TO app_api, app_auth, app_worker', current_database()) \gexec

-- app_owner creates every table in schema public; the other roles may only use what it grants.
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO app_owner;
GRANT USAGE ON SCHEMA public TO app_api, app_auth, app_worker;

-- A stuck request or job cannot hold locks for long. The app sets its own, possibly newer, timeouts when
-- it connects; these cover anything else that logs in as these roles.
ALTER ROLE app_api    SET statement_timeout = '15s';
ALTER ROLE app_api    SET idle_in_transaction_session_timeout = '30s';
ALTER ROLE app_auth   SET statement_timeout = '15s';
ALTER ROLE app_auth   SET idle_in_transaction_session_timeout = '30s';
ALTER ROLE app_worker SET idle_in_transaction_session_timeout = '5min';

COMMIT;
