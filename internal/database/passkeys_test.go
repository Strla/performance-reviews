package database

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
)

// newPasskey returns the parameters of a passkey with a random credential ID, backed up when synced.
func newPasskey(name string, synced bool) db.CreatePasskeyParams {
	flags := int16(0x05) // user present and verified
	if synced {
		flags |= 0x18 // backup eligible and backed up
	}

	return db.CreatePasskeyParams{
		Name:                      name,
		RpID:                      "localhost",
		CredentialID:              newHash(),
		PublicKey:                 []byte{0xa5},
		Transports:                []string{"internal", "hybrid"},
		Flags:                     flags,
		AttestationType:           "none",
		AttestationFormat:         "none",
		AttestationObject:         []byte{0xa3},
		AttestationClientDataJson: []byte("{}"),
		MaxPasskeys:               20,
	}
}

func TestPasskeysAsAPI(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	store := NewStore(database.API)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "ana@example.com")
	bo := createPerson(t, database.Owner, organizationID, "bo@example.com")
	anaSession := startSession(t, database.Owner, ana.ID)
	anaOtherSession := startSession(t, database.Owner, ana.ID)
	boSession := startSession(t, database.Owner, bo.ID)

	as := func(session []byte, fn func(q *db.Queries) error) error {
		return store.AsSession(ctx, session, pgx.ReadWrite, fn)
	}

	userHandle := func(session []byte) []byte {
		t.Helper()

		var handle []byte
		err := as(session, func(q *db.Queries) error {
			var err error
			handle, err = ensurePasskeyUser(ctx, q)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return handle
	}

	create := func(session []byte, params db.CreatePasskeyParams) (db.CreatePasskeyRow, error) {
		var created db.CreatePasskeyRow
		err := as(session, func(q *db.Queries) error {
			var err error
			created, err = q.CreatePasskey(ctx, params)
			return err
		})
		return created, err
	}

	t.Run("each person gets one user handle", func(t *testing.T) {
		first, second := userHandle(anaSession), userHandle(anaOtherSession)
		if len(first) != 32 || !bytes.Equal(first, second) {
			t.Errorf("Ana's handles %x and %x, want the same 32 bytes", first, second)
		}
		if bytes.Equal(userHandle(boSession), first) {
			t.Error("Bo got Ana's handle")
		}

		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			_, err := ensurePasskeyUser(ctx, q)
			return err
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("without a session: err = %v, want no rows", err)
		}
	})

	t.Run("two first registrations at once get the same user handle", func(t *testing.T) {
		carlos := createPerson(t, database.Owner, organizationID, "carlos@example.com")
		first, second := startSession(t, database.Owner, carlos.ID), startSession(t, database.Owner, carlos.ID)

		// The first stores a handle and holds its transaction open; the second waits for it, then must read
		// the handle the first stored rather than come back empty.
		firstTx, err := database.API.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = firstTx.Rollback(ctx) }()
		if _, err := firstTx.Exec(ctx, "SELECT set_config('app.session_token_hash', $1, true)", hex.EncodeToString(first)); err != nil {
			t.Fatal(err)
		}
		firstHandle, err := ensurePasskeyUser(ctx, db.New(database.API).WithTx(firstTx))
		if err != nil {
			t.Fatal(err)
		}

		secondHandle := make(chan []byte, 1)
		secondErr := make(chan error, 1)
		go func() {
			var handle []byte
			err := as(second, func(q *db.Queries) error {
				var err error
				handle, err = ensurePasskeyUser(ctx, q)
				return err
			})
			secondHandle <- handle
			secondErr <- err
		}()

		waitForLockWait(t, database)
		if err := firstTx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-secondErr; err != nil {
			t.Fatalf("second registration: %v", err)
		}
		if handle := <-secondHandle; !bytes.Equal(handle, firstHandle) {
			t.Errorf("second handle %x, want the first's %x", handle, firstHandle)
		}
	})

	anaKey, err := create(anaSession, newPasskey("Ana's laptop", true))
	if err != nil {
		t.Fatal(err)
	}
	boParams := newPasskey("Bo's key", false)
	boKey, err := create(boSession, boParams)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("synced follows the backed-up flag", func(t *testing.T) {
		if !anaKey.Synced || boKey.Synced {
			t.Errorf("synced = %v and %v, want true for a backed-up passkey and false otherwise", anaKey.Synced, boKey.Synced)
		}
	})

	t.Run("people see, rename and delete only their own passkeys", func(t *testing.T) {
		err := as(anaSession, func(q *db.Queries) error {
			passkeys, err := q.ListPasskeys(ctx)
			if err != nil {
				return err
			}
			if len(passkeys) != 1 || passkeys[0].ID != anaKey.ID {
				t.Errorf("Ana lists %+v, want only her passkey", passkeys)
			}

			if _, err := q.RenamePasskey(ctx, db.RenamePasskeyParams{ID: boKey.ID, Name: "Mine now"}); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("renaming Bo's passkey: err = %v, want no rows", err)
			}
			if _, err := q.DeletePasskey(ctx, boKey.ID); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("deleting Bo's passkey: err = %v, want no rows", err)
			}

			renamed, err := q.RenamePasskey(ctx, db.RenamePasskeyParams{ID: anaKey.ID, Name: "Work laptop"})
			if err != nil || renamed.Name != "Work laptop" {
				t.Errorf("renaming her own: %+v, %v", renamed, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("only a passkey's name can change, and nobody adds one for someone else", func(t *testing.T) {
		// Statements that SQL injection could run as Ana.
		asAna := func(statement string, args ...any) error {
			return pgx.BeginTxFunc(ctx, database.API, pgx.TxOptions{}, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('app.session_token_hash', $1, true)", hex.EncodeToString(anaSession)); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, statement, args...)
				return err
			})
		}

		if err := asAna("UPDATE passkeys SET public_key = '\\x00'"); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("changing a public key: err = %v, want permission denied", err)
		}

		err := asAna(`
			INSERT INTO passkeys (person_id, name, rp_id, credential_id, public_key, aaguid, sign_count, flags,
				transports, attachment, attestation_type, attestation_format, attestation_object,
				attestation_client_data_json)
			VALUES ($1, 'Planted', 'localhost', '\x01', '\x01', gen_random_uuid(), 0, 5, '{}', '', 'none', 'none',
				'\x01', '\x01')`, bo.ID)
		if err == nil || !strings.Contains(err.Error(), "row-level security") {
			t.Errorf("adding a passkey for Bo: err = %v, want a row-level security violation", err)
		}
	})

	t.Run("a credential is registered once, for anyone", func(t *testing.T) {
		duplicate := newPasskey("Copy", false)
		duplicate.CredentialID = boParams.CredentialID
		if _, err := create(anaSession, duplicate); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want no rows", err)
		}

		var count int
		if err := database.Owner.QueryRow(ctx, "SELECT count(*) FROM passkeys WHERE credential_id = $1", boParams.CredentialID).Scan(&count); err != nil || count != 1 {
			t.Errorf("%d passkeys with Bo's credential (%v), want 1", count, err)
		}
	})

	t.Run("no more than the most passkeys allowed", func(t *testing.T) {
		limited := newPasskey("One too many", false)
		limited.MaxPasskeys = 1 // Ana has one
		if _, err := create(anaSession, limited); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want no rows", err)
		}
	})

	t.Run("a registration is finished once, by the session that started it", func(t *testing.T) {
		begin := func(session []byte, data string) time.Time {
			t.Helper()

			var expiresAt time.Time
			err := as(session, func(q *db.Queries) error {
				var err error
				expiresAt, err = q.BeginPasskeyRegistration(ctx, []byte(data))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			return expiresAt
		}
		take := func(session []byte) (string, error) {
			var data []byte
			err := as(session, func(q *db.Queries) error {
				var err error
				data, err = q.TakePasskeyRegistration(ctx)
				return err
			})
			return string(data), err
		}

		if until := time.Until(begin(anaSession, `{"try": 1}`)); until < 4*time.Minute || until > 5*time.Minute {
			t.Errorf("registration expires in %v, want 5 minutes", until)
		}
		begin(anaSession, `{"try": 2}`)

		if _, err := take(anaOtherSession); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("Ana's other session took it: err = %v, want no rows", err)
		}
		if data, err := take(anaSession); err != nil || data != `{"try": 2}` {
			t.Errorf("take = %s, %v; want the second start's data", data, err)
		}
		if _, err := take(anaSession); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("second take: err = %v, want no rows", err)
		}

		begin(anaSession, `{"try": 3}`)
		if _, err := database.Owner.Exec(ctx, "UPDATE passkey_ceremonies SET expires_at = now() WHERE token_hash = $1", anaSession); err != nil {
			t.Fatal(err)
		}
		if _, err := take(anaSession); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expired: err = %v, want no rows", err)
		}

		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			_, err := q.BeginPasskeyRegistration(ctx, []byte("{}"))
			return err
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("without a session: err = %v, want no rows", err)
		}
	})

	t.Run("deactivating a person ends their open registrations", func(t *testing.T) {
		err := as(boSession, func(q *db.Queries) error {
			_, err := q.BeginPasskeyRegistration(ctx, []byte("{}"))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE id = $1", bo.ID); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'active', deactivated_at = NULL WHERE id = $1", bo.ID); err != nil {
				t.Error(err)
			}
		}()

		var open int
		if err := database.Owner.QueryRow(ctx, "SELECT count(*) FROM passkey_ceremonies WHERE person_id = $1", bo.ID).Scan(&open); err != nil || open != 0 {
			t.Errorf("%d open registrations (%v), want none", open, err)
		}
	})

	t.Run("app_api cannot sign anyone in with a passkey", func(t *testing.T) {
		statements := []string{
			"SELECT count(*) FROM passkey_ceremonies",
			"SELECT count(*) FROM passkey_sign_in_keys",
			"SELECT begin_passkey_sign_in(sha256('x'), '{}')",
			"SELECT take_passkey_sign_in(sha256('x'))",
			"SELECT start_passkey_session('\\x01', 0, false, 5::smallint, sha256('x'), NULL)",
			"UPDATE passkey_users SET user_handle = sha256('x')",
		}
		for _, statement := range statements {
			_, err := database.API.Exec(ctx, statement)
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s: err = %v, want permission denied", statement, err)
			}
		}
	})
}

func TestPasskeySignInAsAuth(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	store := NewStore(database.API)
	signIns := db.New(database.Auth)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "ana@example.com")
	bo := createPerson(t, database.Owner, organizationID, "bo@example.com")

	register := func(personID uuid.UUID) (db.CreatePasskeyParams, []byte) {
		t.Helper()

		params := newPasskey("Passkey", true)
		var handle []byte
		err := store.AsSession(ctx, startSession(t, database.Owner, personID), pgx.ReadWrite, func(q *db.Queries) error {
			var err error
			if handle, err = ensurePasskeyUser(ctx, q); err != nil {
				return err
			}
			_, err = q.CreatePasskey(ctx, params)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return params, handle
	}
	anaKey, anaHandle := register(ana.ID)
	boKey, _ := register(bo.ID)

	t.Run("app_auth reads no table and adds no passkey", func(t *testing.T) {
		statements := []string{
			"SELECT count(*) FROM passkeys",
			"SELECT count(*) FROM passkey_users",
			"SELECT count(*) FROM passkey_ceremonies",
			"SELECT count(*) FROM people",
			"SELECT count(*) FROM sessions",
			"SELECT begin_passkey_registration('{}')",
			"SELECT touch_session(sha256('x'))",
		}
		for _, statement := range statements {
			_, err := database.Auth.Exec(ctx, statement)
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s: err = %v, want permission denied", statement, err)
			}
		}
	})

	t.Run("a sign-in is finished once, within 5 minutes", func(t *testing.T) {
		ceremony := newHash()
		expiresAt, err := signIns.BeginPasskeySignIn(ctx, db.BeginPasskeySignInParams{CeremonyHash: ceremony, SessionData: []byte(`{"challenge": "c"}`)})
		if err != nil {
			t.Fatal(err)
		}
		if until := time.Until(expiresAt); until < 4*time.Minute || until > 5*time.Minute {
			t.Errorf("sign-in expires in %v, want 5 minutes", until)
		}

		if data, err := signIns.TakePasskeySignIn(ctx, ceremony); err != nil || string(data) != `{"challenge": "c"}` {
			t.Errorf("take = %s, %v", data, err)
		}
		if _, err := signIns.TakePasskeySignIn(ctx, ceremony); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("second take: err = %v, want no rows", err)
		}

		expired := newHash()
		if _, err := signIns.BeginPasskeySignIn(ctx, db.BeginPasskeySignInParams{CeremonyHash: expired, SessionData: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE passkey_ceremonies SET expires_at = now() WHERE token_hash = $1", expired); err != nil {
			t.Fatal(err)
		}
		if _, err := signIns.TakePasskeySignIn(ctx, expired); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expired: err = %v, want no rows", err)
		}
	})

	t.Run("no more than 10000 sign-ins are open", func(t *testing.T) {
		_, err := database.Owner.Exec(ctx, `
			INSERT INTO passkey_ceremonies (token_hash, session_data)
			SELECT sha256(('open ' || i)::bytea), '{}' FROM generate_series(1, 10000) AS i`)
		if err != nil {
			t.Fatal(err)
		}

		begin := func() error {
			_, err := signIns.BeginPasskeySignIn(ctx, db.BeginPasskeySignInParams{CeremonyHash: newHash(), SessionData: []byte("{}")})
			return err
		}
		if err := begin(); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("sign-in 10001: err = %v, want no rows", err)
		}

		if _, err := database.Owner.Exec(ctx, "UPDATE passkey_ceremonies SET expires_at = now() WHERE token_hash = sha256('open 1')"); err != nil {
			t.Fatal(err)
		}
		if err := begin(); err != nil {
			t.Errorf("after one expired: %v", err)
		}

		if _, err := database.Owner.Exec(ctx, "DELETE FROM passkey_ceremonies"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("app_auth finds active people's passkeys with their user handle", func(t *testing.T) {
		found, err := signIns.GetPasskeyForSignIn(ctx, anaKey.CredentialID)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(found.UserHandle, anaHandle) || !bytes.Equal(found.PublicKey, anaKey.PublicKey) || found.Flags != anaKey.Flags {
			t.Errorf("found %+v, want Ana's passkey and handle", found)
		}

		if _, err := signIns.GetPasskeyForSignIn(ctx, newHash()); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("unknown passkey: err = %v, want no rows", err)
		}
	})

	start := func(credentialID []byte, signCount int64, cloneWarning bool, previous []byte) ([]byte, uuid.UUID, error) {
		session := newHash()
		personID, err := signIns.StartPasskeySession(ctx, db.StartPasskeySessionParams{
			CredentialID:        credentialID,
			SignCount:           signCount,
			CloneWarning:        cloneWarning,
			Flags:               0x1d,
			SessionHash:         session,
			PreviousSessionHash: previous,
		})
		return session, personID, err
	}

	stored := func() (signCount int64, cloneWarning bool, lastUsed *time.Time) {
		t.Helper()

		err := database.Owner.QueryRow(ctx, "SELECT sign_count, clone_warning, last_used_at FROM passkeys WHERE credential_id = $1", anaKey.CredentialID).
			Scan(&signCount, &cloneWarning, &lastUsed)
		if err != nil {
			t.Fatal(err)
		}
		return signCount, cloneWarning, lastUsed
	}

	t.Run("a sign-in starts a session and ends the one the browser had", func(t *testing.T) {
		previous := startSession(t, database.Owner, bo.ID)
		session, personID, err := start(anaKey.CredentialID, 5, false, previous)
		if err != nil {
			t.Fatal(err)
		}
		if personID != ana.ID {
			t.Errorf("signed in %v, want Ana", personID)
		}

		var sessions int
		err = database.Owner.QueryRow(ctx, "SELECT count(*) FROM sessions WHERE token_hash IN ($1, $2)", session, previous).Scan(&sessions)
		if err != nil || sessions != 1 {
			t.Errorf("%d of the new and previous sessions exist (%v), want only the new one", sessions, err)
		}
		if err := store.AsSession(ctx, session, pgx.ReadOnly, func(q *db.Queries) error {
			me, err := q.GetMe(ctx)
			if err == nil && me.ID != ana.ID {
				t.Errorf("the new session is %v's, want Ana's", me.ID)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}

		if signCount, _, lastUsed := stored(); signCount != 5 || lastUsed == nil {
			t.Errorf("sign count %d, last used %v; want 5 and a time", signCount, lastUsed)
		}
	})

	t.Run("the sign count never goes back and a clone warning stays", func(t *testing.T) {
		if _, _, err := start(anaKey.CredentialID, 3, true, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := start(anaKey.CredentialID, 4, false, nil); err != nil {
			t.Fatal(err)
		}
		if signCount, cloneWarning, _ := stored(); signCount != 5 || !cloneWarning {
			t.Errorf("sign count %d, clone warning %v; want 5 and true", signCount, cloneWarning)
		}
	})

	t.Run("an unknown passkey or a deactivated person signs no one in", func(t *testing.T) {
		if _, _, err := start(newHash(), 0, false, nil); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("unknown passkey: err = %v, want no rows", err)
		}

		if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE id = $1", bo.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := signIns.GetPasskeyForSignIn(ctx, boKey.CredentialID); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("finding a deactivated person's passkey: err = %v, want no rows", err)
		}
		if _, _, err := start(boKey.CredentialID, 0, false, nil); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("signing in a deactivated person: err = %v, want no rows", err)
		}
	})

	t.Run("deleting a person deletes their passkeys and open registrations", func(t *testing.T) {
		boSession := startSession(t, database.Owner, bo.ID)
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'active', deactivated_at = NULL WHERE id = $1", bo.ID); err != nil {
			t.Fatal(err)
		}
		err := store.AsSession(ctx, boSession, pgx.ReadWrite, func(q *db.Queries) error {
			_, err := q.BeginPasskeyRegistration(ctx, []byte("{}"))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}

		if _, err := database.Owner.Exec(ctx, "DELETE FROM people WHERE id = $1", bo.ID); err != nil {
			t.Fatal(err)
		}

		var left int
		err = database.Owner.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM passkeys WHERE person_id = $1)
				+ (SELECT count(*) FROM passkey_users WHERE person_id = $1)
				+ (SELECT count(*) FROM passkey_ceremonies WHERE person_id = $1)`, bo.ID).Scan(&left)
		if err != nil || left != 0 {
			t.Errorf("%d rows left (%v), want none", left, err)
		}
	})
}

// An install bootstrapped before passkeys has no app_auth role; the migration says how to add it, and running
// the bootstrap script again lets it through. Dropping the role changes the whole server, so the test has its own.
func TestPasskeyMigrationNeedsTheAuthRole(t *testing.T) {
	t.Parallel()
	database := databasetest.StartServer(t)
	ctx := t.Context()

	database.Auth.Close()
	if _, err := database.Superuser.Exec(ctx, "DROP OWNED BY app_auth; DROP ROLE app_auth"); err != nil {
		t.Fatal(err)
	}

	_, err := Migrate(ctx, database.Owner)
	if err == nil || !strings.Contains(err.Error(), "run deploy/postgres/bootstrap.sql again") {
		t.Fatalf("migrating without app_auth: err = %v, want advice to run the bootstrap script", err)
	}

	code, output, err := database.Container.Exec(ctx, []string{"psql", "-U", "postgres", "-d", "app", "-f", "/docker-entrypoint-initdb.d/bootstrap.sql"})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		out, _ := io.ReadAll(output)
		t.Fatalf("bootstrap exited %d: %s", code, out)
	}

	applied, err := Migrate(ctx, database.Owner)
	if err != nil {
		t.Fatalf("migrating after the bootstrap script: %v", err)
	}
	if len(applied) == 0 || applied[0] != 5 {
		t.Errorf("applied %v, want the passkeys migration and later ones", applied)
	}

	if err := CheckAuthRole(ctx, databasetest.Open(t, database.RoleURL(t, "app_auth"))); err != nil {
		t.Errorf("app_auth after the bootstrap script: %v", err)
	}
}

// ensurePasskeyUser stores a user handle for the current person unless they have one, and returns theirs, as
// the API does.
func ensurePasskeyUser(ctx context.Context, q *db.Queries) ([]byte, error) {
	if err := q.CreatePasskeyUser(ctx, newHash()); err != nil {
		return nil, err
	}

	return q.GetPasskeyUserHandle(ctx)
}

func TestEndOtherSessions(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	store := NewStore(database.API)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "ana@example.com")
	bo := createPerson(t, database.Owner, organizationID, "bo@example.com")
	anaHere, anaLaptop, anaPhone := startSession(t, database.Owner, ana.ID), startSession(t, database.Owner, ana.ID), startSession(t, database.Owner, ana.ID)
	boSession := startSession(t, database.Owner, bo.ID)

	endOthers := func(run func(context.Context, pgx.TxAccessMode, func(*db.Queries) error) error) (int64, error) {
		var ended int64
		err := run(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			var err error
			ended, err = q.EndOtherSessions(ctx)
			return err
		})
		return ended, err
	}
	asSession := func(session []byte) func(context.Context, pgx.TxAccessMode, func(*db.Queries) error) error {
		return func(ctx context.Context, access pgx.TxAccessMode, fn func(*db.Queries) error) error {
			return store.AsSession(ctx, session, access, fn)
		}
	}
	alive := func(session []byte) bool {
		t.Helper()

		var exists bool
		if err := database.Owner.QueryRow(ctx, "SELECT EXISTS (SELECT FROM sessions WHERE token_hash = $1)", session).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}

	if ended, err := endOthers(store.Anonymous); err != nil || ended != 0 {
		t.Errorf("without a session: ended %d (%v), want 0", ended, err)
	}

	ended, err := endOthers(asSession(anaHere))
	if err != nil || ended != 2 {
		t.Fatalf("ended %d (%v), want Ana's other 2", ended, err)
	}
	if !alive(anaHere) || alive(anaLaptop) || alive(anaPhone) || !alive(boSession) {
		t.Errorf("sessions alive: Ana here %v, laptop %v, phone %v, Bo %v; want only Ana here and Bo",
			alive(anaHere), alive(anaLaptop), alive(anaPhone), alive(boSession))
	}
}

func TestFreshSignIn(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	store := NewStore(database.API)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "ana@example.com")
	session := startSession(t, database.Owner, ana.ID)

	recent := func() bool {
		t.Helper()
		var got bool
		err := store.AsSession(ctx, session, pgx.ReadOnly, func(q *db.Queries) error {
			var err error
			got, err = q.SessionIsRecent(ctx, 600)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if !recent() {
		t.Error("a session that just started is not recent")
	}
	if _, err := database.Owner.Exec(ctx, "UPDATE sessions SET created_at = now() - interval '11 minutes' WHERE token_hash = $1", session); err != nil {
		t.Fatal(err)
	}
	if recent() {
		t.Error("a session that started 11 minutes ago counts as recent")
	}

	var anonymous bool
	err := store.Anonymous(ctx, pgx.ReadOnly, func(q *db.Queries) error {
		var err error
		anonymous, err = q.SessionIsRecent(ctx, 600)
		return err
	})
	if err != nil || anonymous {
		t.Errorf("without a session: %v, %v; want false", anonymous, err)
	}
}

func TestRevokeSignIns(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	owner := db.New(database.Owner)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "ana@example.com")
	bo := createPerson(t, database.Owner, organizationID, "bo@example.com")
	for _, person := range []uuid.UUID{ana.ID, ana.ID, bo.ID} {
		startSession(t, database.Owner, person)
	}
	if _, err := database.Owner.Exec(ctx, "INSERT INTO passkey_users (person_id, user_handle) VALUES ($1, sha256('ana'))", ana.ID); err != nil {
		t.Fatal(err)
	}
	_, err := database.Owner.Exec(ctx, `
		INSERT INTO passkeys (person_id, name, rp_id, credential_id, public_key, aaguid, sign_count, flags, transports,
			attachment, attestation_type, attestation_format, attestation_object, attestation_client_data_json)
		SELECT $1, 'Key ' || i, 'localhost', sha256(('key ' || i)::bytea), '\x01', gen_random_uuid(), 0, 5, '{}', '',
			'none', 'none', '\x01', '\x01'
		FROM generate_series(1, 2) AS i`, ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Owner.Exec(ctx, "INSERT INTO oidc_identities (issuer, subject, person_id, email) VALUES ('https://accounts.google.com', 'ana', $1, 'ana@example.com')", ana.ID); err != nil {
		t.Fatal(err)
	}

	got, err := owner.RevokeSignIns(ctx, "ANA@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if want := (db.RevokeSignInsRow{People: 1, Sessions: 2, Passkeys: 2, Accounts: 1}); got != want {
		t.Errorf("RevokeSignIns = %+v, want %+v", got, want)
	}

	var boSessions int
	if err := database.Owner.QueryRow(ctx, "SELECT count(*) FROM sessions WHERE person_id = $1", bo.ID).Scan(&boSessions); err != nil || boSessions != 1 {
		t.Errorf("Bo's sessions = %d, %v; want 1, untouched", boSessions, err)
	}

	if got, err := owner.RevokeSignIns(ctx, "nobody@example.com"); err != nil || got.People != 0 {
		t.Errorf("an unknown address: %+v, %v; want no one", got, err)
	}
}
