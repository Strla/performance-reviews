-- name: CreatePasskeyUser :exec
-- Stores new_handle as the current person's WebAuthn user handle unless they have one. Read it with
-- GetPasskeyUserHandle, in a statement of its own: one that also read it would not see a handle that a
-- concurrent transaction stored while this one waited for it (PostgreSQL 13.2.1, Read Committed).
INSERT INTO passkey_users (person_id, user_handle)
SELECT current_person_id(), @new_handle
WHERE current_person_id() IS NOT NULL
ON CONFLICT (person_id) DO NOTHING;

-- name: GetPasskeyUserHandle :one
-- Returns pgx.ErrNoRows when there is no current person, or they have no user handle.
SELECT user_handle FROM passkey_users WHERE person_id = current_person_id();

-- name: ListPasskeyCredentialIDs :many
SELECT credential_id FROM passkeys WHERE person_id = current_person_id();

-- name: BeginPasskeyRegistration :one
-- Returns pgx.ErrNoRows without a current person.
SELECT begin_passkey_registration(@session_data) AS expires_at;

-- name: TakePasskeyRegistration :one
-- Returns pgx.ErrNoRows when the current session has no open registration, or it expired.
SELECT take_passkey_registration() AS session_data;

-- name: CreatePasskey :one
-- Adds a passkey for the current person while they have fewer than max_passkeys. Returns pgx.ErrNoRows when
-- they have that many, or when anyone has registered the credential already; CountPasskeys tells which. The
-- limit is soft: requests that run at the same moment may pass it together.
INSERT INTO passkeys (person_id, name, rp_id, credential_id, public_key, aaguid, sign_count, flags, transports,
    attachment, attestation_type, attestation_format, attestation_object, attestation_client_data_json)
SELECT current_person_id(), @name, @rp_id, @credential_id, @public_key, @aaguid, @sign_count, @flags,
    @transports::text[], @attachment, @attestation_type, @attestation_format, @attestation_object,
    @attestation_client_data_json
WHERE (SELECT count(*) FROM passkeys AS k WHERE k.person_id = current_person_id()) < @max_passkeys::bigint
ON CONFLICT (credential_id) DO NOTHING
RETURNING id, name, synced, created_at, last_used_at;

-- name: CountPasskeys :one
SELECT count(*) FROM passkeys WHERE person_id = current_person_id();

-- name: ListPasskeys :many
SELECT id, name, synced, created_at, last_used_at
FROM passkeys
WHERE person_id = current_person_id()
ORDER BY created_at, id;

-- name: RenamePasskey :one
-- Returns pgx.ErrNoRows when the current person has no passkey with this id.
UPDATE passkeys SET name = @name
WHERE id = @id AND person_id = current_person_id()
RETURNING id, name, synced, created_at, last_used_at;

-- name: DeletePasskey :one
-- Returns the deleted passkey's name, or pgx.ErrNoRows when the current person has no passkey with this id.
DELETE FROM passkeys WHERE id = @id AND person_id = current_person_id()
RETURNING name;

-- name: SessionIsRecent :one
-- Whether the current session started within max_age_seconds, as changing how someone signs in requires.
SELECT current_session_is_recent(@max_age_seconds) AS recent;

-- name: SecurityNoticeRecipient :one
-- Run as app_worker. Returns pgx.ErrNoRows unless the person is active.
SELECT security_notice_recipient(@person_id) AS email;

-- name: BeginPasskeySignIn :one
-- Run as app_auth. Returns pgx.ErrNoRows while too many sign-ins are open.
SELECT begin_passkey_sign_in(@ceremony_hash, @session_data) AS expires_at;

-- name: TakePasskeySignIn :one
-- Run as app_auth. Returns pgx.ErrNoRows when there is no such open sign-in, or it expired.
SELECT take_passkey_sign_in(@ceremony_hash) AS session_data;

-- name: GetPasskeyForSignIn :one
-- Run as app_auth. Returns pgx.ErrNoRows when no active person has this passkey.
SELECT * FROM passkey_sign_in_keys WHERE credential_id = @credential_id;

-- name: StartPasskeySession :one
-- Run as app_auth. Returns pgx.ErrNoRows when the passkey is gone or its person is deactivated.
SELECT start_passkey_session(@credential_id, @sign_count, @clone_warning, @flags, @session_hash,
    sqlc.narg(previous_session_hash)) AS person_id;
