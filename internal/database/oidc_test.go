package database

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/database/db"
)

func TestSingleSignOnAsAuth(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	signIns := db.New(database.Auth)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "ana@example.com")
	bo := createPerson(t, database.Owner, organizationID, "bo@example.com")
	cy := createPerson(t, database.Owner, organizationID, "cy@example.com")
	deactivate := func(personID uuid.UUID) {
		t.Helper()
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE id = $1", personID); err != nil {
			t.Fatal(err)
		}
	}
	deactivate(cy.ID)

	t.Run("only app_auth takes part, and it reads no table", func(t *testing.T) {
		for _, statement := range []string{
			"SELECT begin_oidc_flow(sha256('x'), '{}')",
			"SELECT take_oidc_flow(sha256('x'))",
			"SELECT start_oidc_session('i', 's', 'ana@example.com', true, sha256('x'), NULL)",
			"SELECT count(*) FROM oidc_identities",
			"SELECT count(*) FROM oidc_flows",
		} {
			_, err := database.API.Exec(ctx, statement)
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("app_api %s: err = %v, want permission denied", statement, err)
			}
		}
		for _, statement := range []string{"SELECT count(*) FROM oidc_identities", "SELECT count(*) FROM oidc_flows"} {
			_, err := database.Auth.Exec(ctx, statement)
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("app_auth %s: err = %v, want permission denied", statement, err)
			}
		}
	})

	t.Run("a flow is taken once, within 10 minutes", func(t *testing.T) {
		flow := newHash()
		expiresAt, err := signIns.BeginOIDCFlow(ctx, db.BeginOIDCFlowParams{FlowHash: flow, Data: []byte(`{"nonce": "n"}`)})
		if err != nil {
			t.Fatal(err)
		}
		if until := time.Until(expiresAt); until < 9*time.Minute || until > 10*time.Minute {
			t.Errorf("flow expires in %v, want 10 minutes", until)
		}

		if data, err := signIns.TakeOIDCFlow(ctx, flow); err != nil || string(data) != `{"nonce": "n"}` {
			t.Errorf("take = %s, %v", data, err)
		}
		if _, err := signIns.TakeOIDCFlow(ctx, flow); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("second take: err = %v, want no rows", err)
		}

		expired := newHash()
		if _, err := signIns.BeginOIDCFlow(ctx, db.BeginOIDCFlowParams{FlowHash: expired, Data: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE oidc_flows SET expires_at = now() WHERE flow_hash = $1", expired); err != nil {
			t.Fatal(err)
		}
		if _, err := signIns.TakeOIDCFlow(ctx, expired); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expired: err = %v, want no rows", err)
		}
	})

	t.Run("no more than 10000 flows are open", func(t *testing.T) {
		_, err := database.Owner.Exec(ctx, `
			INSERT INTO oidc_flows (flow_hash, data)
			SELECT sha256(('open ' || i)::bytea), '{}' FROM generate_series(1, 10000) AS i`)
		if err != nil {
			t.Fatal(err)
		}

		begin := func() error {
			_, err := signIns.BeginOIDCFlow(ctx, db.BeginOIDCFlowParams{FlowHash: newHash(), Data: []byte("{}")})
			return err
		}
		if err := begin(); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("flow 10001: err = %v, want no rows", err)
		}

		if _, err := database.Owner.Exec(ctx, "UPDATE oidc_flows SET expires_at = now() WHERE flow_hash = sha256('open 1')"); err != nil {
			t.Fatal(err)
		}
		if err := begin(); err != nil {
			t.Errorf("after one expired: %v", err)
		}

		if _, err := database.Owner.Exec(ctx, "DELETE FROM oidc_flows"); err != nil {
			t.Fatal(err)
		}
	})

	const google, keycloak = "https://accounts.google.com", "https://sso.example.com/realms/acme"
	sessionOf := func(hash []byte) uuid.UUID {
		t.Helper()
		var person uuid.UUID
		err := database.Owner.QueryRow(ctx, "SELECT person_id FROM sessions WHERE token_hash = $1", hash).Scan(&person)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return person
	}
	identities := func() []string {
		t.Helper()
		rows, err := database.Owner.Query(ctx, `
			SELECT i.issuer || ' ' || i.subject || ' ' || p.email || ' ' || i.email
			FROM oidc_identities AS i JOIN people AS p ON p.id = i.person_id
			ORDER BY i.created_at, i.issuer`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Each step builds on the ones before it.
	steps := []struct {
		name    string
		account db.StartOIDCSessionParams
		want    string
		person  uuid.UUID
	}{
		{
			name:    "a first sign-in whose email the provider does not vouch for",
			account: db.StartOIDCSessionParams{Issuer: google, Subject: "ana-google", Email: "ana@example.com"},
			want:    "untrusted",
		},
		{
			name:    "a first sign-in with a vouched email nobody here has",
			account: db.StartOIDCSessionParams{Issuer: google, Subject: "dan-google", Email: "dan@example.com", EmailTrusted: true},
			want:    "unknown",
		},
		{
			name:    "a first sign-in with a vouched email in other letter case links the account",
			account: db.StartOIDCSessionParams{Issuer: google, Subject: "ana-google", Email: "ANA@Example.com", EmailTrusted: true},
			want:    "signed-in",
			person:  ana.ID,
		},
		{
			name:    "the linked account signs in whatever its email says now",
			account: db.StartOIDCSessionParams{Issuer: google, Subject: "ana-google", Email: "ana@elsewhere.example"},
			want:    "signed-in",
			person:  ana.ID,
		},
		{
			name:    "another account at the same provider with the same email",
			account: db.StartOIDCSessionParams{Issuer: google, Subject: "ana-personal", Email: "ana@example.com", EmailTrusted: true},
			want:    "taken",
		},
		{
			name:    "the same email at another provider links that provider's account too",
			account: db.StartOIDCSessionParams{Issuer: keycloak, Subject: "ana", Email: "ana@example.com", EmailTrusted: true},
			want:    "signed-in",
			person:  ana.ID,
		},
		{
			name:    "an email that differs only by a pattern character",
			account: db.StartOIDCSessionParams{Issuer: keycloak, Subject: "b_", Email: "b_@example.com", EmailTrusted: true},
			want:    "unknown",
		},
		{
			name:    "a deactivated person's email",
			account: db.StartOIDCSessionParams{Issuer: google, Subject: "cy-google", Email: "cy@example.com", EmailTrusted: true},
			want:    "unknown",
		},
		{
			name:    "Bo's first sign-in",
			account: db.StartOIDCSessionParams{Issuer: google, Subject: "bo-google", Email: "bo@example.com", EmailTrusted: true},
			want:    "signed-in",
			person:  bo.ID,
		},
	}
	for _, step := range steps {
		session := newHash()
		step.account.SessionHash = session
		outcome, err := signIns.StartOIDCSession(ctx, step.account)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if outcome != step.want || sessionOf(session) != step.person {
			t.Errorf("%s: %s with a session for %v; want %s with one for %v", step.name, outcome, sessionOf(session), step.want, step.person)
		}
	}

	want := []string{
		google + " ana-google ana@example.com ANA@Example.com",
		keycloak + " ana ana@example.com ana@example.com",
		google + " bo-google bo@example.com bo@example.com",
	}
	if got := identities(); !slices.Equal(got, want) {
		t.Errorf("identities = %q, want %q", got, want)
	}

	t.Run("a sign-in replaces the session the browser had", func(t *testing.T) {
		previous := startSession(t, database.Owner, bo.ID)
		session := newHash()
		outcome, err := signIns.StartOIDCSession(ctx, db.StartOIDCSessionParams{
			Issuer: google, Subject: "bo-google", SessionHash: session, PreviousSessionHash: previous,
		})
		if err != nil || outcome != "signed-in" {
			t.Fatalf("outcome = %s, %v", outcome, err)
		}
		if sessionOf(previous) != uuid.Nil() || sessionOf(session) != bo.ID {
			t.Errorf("previous session for %v, new one for %v; want none and Bo", sessionOf(previous), sessionOf(session))
		}
	})

	t.Run("a deactivated person's linked account signs no one in", func(t *testing.T) {
		deactivate(bo.ID)
		session := newHash()
		outcome, err := signIns.StartOIDCSession(ctx, db.StartOIDCSessionParams{Issuer: google, Subject: "bo-google", SessionHash: session})
		if err != nil || outcome != "deactivated" || sessionOf(session) != uuid.Nil() {
			t.Errorf("outcome = %s, %v, session for %v; want deactivated without a session", outcome, err, sessionOf(session))
		}
	})

	t.Run("deleting a person deletes their linked accounts", func(t *testing.T) {
		if _, err := database.Owner.Exec(ctx, "DELETE FROM sessions WHERE person_id = $1", bo.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "DELETE FROM people WHERE id = $1", bo.ID); err != nil {
			t.Fatal(err)
		}
		if got := identities(); len(got) != 2 {
			t.Errorf("identities = %q, want Ana's two", got)
		}
	})

	t.Run("the cleanup deletes expired flows", func(t *testing.T) {
		live := newHash()
		if _, err := signIns.BeginOIDCFlow(ctx, db.BeginOIDCFlowParams{FlowHash: live, Data: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "INSERT INTO oidc_flows (flow_hash, data, expires_at) VALUES ($1, '{}', now())", newHash()); err != nil {
			t.Fatal(err)
		}
		if _, err := db.New(database.Worker).PurgeExpiredSignIns(ctx); err != nil {
			t.Fatal(err)
		}

		var left int
		var kept bool
		err := database.Owner.QueryRow(ctx, "SELECT count(*), bool_or(flow_hash = $1) FROM oidc_flows", live).Scan(&left, &kept)
		if err != nil || left != 1 || !kept {
			t.Errorf("%d flows left, the live one kept %v (%v); want only the live one", left, kept, err)
		}
	})
}
