package database

import (
	"errors"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
)

func TestRateLimits(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	api := db.New(database.API)

	limit := db.HitRateLimitParams{LimitKey: "test:a", WindowSeconds: 3600, MaxHits: 3}
	for hit := 1; hit <= 3; hit++ {
		if wait, err := api.HitRateLimit(ctx, limit); err != nil || wait != 0 {
			t.Fatalf("hit %d = %d, %v; want 0", hit, wait, err)
		}
	}
	if wait, err := api.HitRateLimit(ctx, limit); err != nil || wait < 1 || wait > 3600 {
		t.Errorf("hit 4 = %d, %v; want the seconds left in the hour", wait, err)
	}

	waits := db.RateLimitWaitParams{LimitKey: "test:a", WindowSeconds: 3600, MaxHits: 3}
	if wait, err := api.RateLimitWait(ctx, waits); err != nil || wait < 1 {
		t.Errorf("RateLimitWait after the limit = %d, %v; want the seconds left", wait, err)
	}
	waits.MaxHits = 10
	if wait, err := api.RateLimitWait(ctx, waits); err != nil || wait != 0 {
		t.Errorf("RateLimitWait under a higher limit = %d, %v; want 0", wait, err)
	}
	if wait, err := api.HitRateLimit(ctx, db.HitRateLimitParams{LimitKey: "test:b", WindowSeconds: 3600, MaxHits: 3}); err != nil || wait != 0 {
		t.Errorf("another key = %d, %v; want 0", wait, err)
	}

	var hits int
	if err := database.Owner.QueryRow(ctx, "SELECT hits FROM rate_limits WHERE key = 'test:a'").Scan(&hits); err != nil || hits != 4 {
		t.Errorf("hits counted = %d, %v; want 4, the refused one included", hits, err)
	}
}

func TestEmailCodes(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	api := db.New(database.API)
	worker := db.New(database.Worker)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "Ana@Example.com")
	bo := createPerson(t, database.Owner, organizationID, "bo@example.com")
	if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE id = $1", bo.ID); err != nil {
		t.Fatal(err)
	}
	admin := createPerson(t, database.Owner, organizationID, "admin@example.com")

	// request starts a sign-in for email, and stores hmac as the code's HMAC as the job would; it returns the
	// cookie's token hash and whether the job would send the code.
	request := func(email string, hmac []byte) ([]byte, bool) {
		t.Helper()
		token := newHash()
		id, err := api.CreateEmailCode(ctx, db.CreateEmailCodeParams{TokenHash: token, Email: email})
		if err != nil {
			t.Fatal(err)
		}
		to, err := worker.PrepareEmailCode(ctx, db.PrepareEmailCodeParams{ID: id, CodeHmac: hmac})
		if errors.Is(err, pgx.ErrNoRows) {
			return token, false
		}
		if err != nil {
			t.Fatal(err)
		}
		if to != "" && to != ana.Email && to != admin.Email {
			t.Errorf("PrepareEmailCode sends to %q, want a stored address", to)
		}
		return token, to != ""
	}
	try := func(token, candidate, session, previous []byte) string {
		t.Helper()
		outcome, err := api.SignInWithEmailCode(ctx, db.SignInWithEmailCodeParams{TokenHash: token, Candidate: candidate, SessionHash: session, PreviousSessionHash: previous})
		if err != nil {
			t.Fatal(err)
		}
		return outcome
	}
	right, wrong := newHash(), newHash()

	t.Run("nothing is sent to an unknown, deactivated or look-alike address, which answers a wrong code like any other", func(t *testing.T) {
		// The database's locale folds the dotted İ into i; addresses are compared by their ASCII letters only.
		for _, email := range []string{"nobody@example.com", "bo@example.com", "admİn@example.com"} {
			token, sent := request(email, right)
			if sent {
				t.Errorf("%s: the job would send a code", email)
			}
			if got := try(token, wrong, newHash(), nil); got != "wrong" {
				t.Errorf("%s: a wrong code = %q, want wrong, as for an address that has a person", email, got)
			}
			if got := try(token, right, newHash(), nil); got != "expired" {
				t.Errorf("%s: the right code = %q, want expired", email, got)
			}
		}
	})

	t.Run("the right code signs in once, in place of the previous session", func(t *testing.T) {
		token, sent := request("ANA@example.com", right)
		if !sent {
			t.Fatal("no code would be sent to Ana in other letter case")
		}
		if _, err := api.GetEmailCodeID(ctx, token); err != nil {
			t.Fatalf("GetEmailCodeID: %v", err)
		}

		previous := startSession(t, database.Owner, ana.ID)
		if got := try(token, wrong, newHash(), previous); got != "wrong" {
			t.Fatalf("wrong code = %q", got)
		}
		if !sessionExists(t, database, previous) {
			t.Error("a wrong code ended the previous session")
		}

		session := newHash()
		if got := try(token, right, session, previous); got != "signed-in" {
			t.Fatalf("right code = %q", got)
		}
		if !sessionExists(t, database, session) || sessionExists(t, database, previous) {
			t.Error("want the new session and not the previous one")
		}
		if got := try(token, right, newHash(), nil); got != "expired" {
			t.Errorf("the same code again = %q, want expired", got)
		}
		if _, err := api.GetEmailCodeID(ctx, token); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetEmailCodeID of a used code: err = %v, want no rows", err)
		}
	})

	t.Run("a code signs in the person it was sent to, even after the address moves to someone else", func(t *testing.T) {
		token, sent := request("admin@example.com", right)
		if !sent {
			t.Fatal("no code would be sent to admin@example.com")
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET email = 'former-admin@example.com' WHERE id = $1", admin.ID); err != nil {
			t.Fatal(err)
		}
		createPerson(t, database.Owner, organizationID, "admin@example.com")

		session := newHash()
		if got := try(token, right, session, nil); got != "signed-in" {
			t.Fatalf("right code = %q", got)
		}
		var person uuid.UUID
		if err := database.Owner.QueryRow(ctx, "SELECT person_id FROM sessions WHERE token_hash = $1", session).Scan(&person); err != nil || person != admin.ID {
			t.Errorf("session for %v (%v), want the person the code was sent to, %v", person, err, admin.ID)
		}
	})

	t.Run("five wrong codes use a request up", func(t *testing.T) {
		token, _ := request("ana@example.com", right)
		for i := range 5 {
			if got := try(token, wrong, newHash(), nil); got != "wrong" {
				t.Fatalf("wrong code %d = %q", i+1, got)
			}
		}
		if got := try(token, right, newHash(), nil); got != "expired" {
			t.Errorf("the right code after five wrong ones = %q, want expired", got)
		}
	})

	t.Run("a new request replaces the address's unused code", func(t *testing.T) {
		first, _ := request("ana@example.com", right)
		second, _ := request("ana@example.com", right)
		if got := try(first, right, newHash(), nil); got != "expired" {
			t.Errorf("the replaced code = %q, want expired", got)
		}
		if got := try(second, right, newHash(), nil); got != "signed-in" {
			t.Errorf("the new code = %q, want signed-in", got)
		}
	})

	t.Run("an expired code does not work", func(t *testing.T) {
		token, _ := request("ana@example.com", right)
		if _, err := database.Owner.Exec(ctx, "UPDATE email_codes SET expires_at = now() WHERE token_hash = $1", token); err != nil {
			t.Fatal(err)
		}
		if got := try(token, right, newHash(), nil); got != "expired" {
			t.Errorf("expired code = %q", got)
		}
	})

	t.Run("20 wrong codes a day lock the address, whatever the requests", func(t *testing.T) {
		// Ana's address already has the 5 + 1 wrong codes of the subtests before, which share her address.
		var failures int
		if err := database.Owner.QueryRow(ctx, "SELECT coalesce(sum(hits), 0) FROM rate_limits WHERE key = 'email-code-failures:' || encode(sha256('ana@example.com'), 'hex')").Scan(&failures); err != nil {
			t.Fatal(err)
		}
		for failures < 20 {
			token, _ := request("ana@example.com", right)
			for range 5 {
				if failures == 20 {
					break
				}
				if got := try(token, wrong, newHash(), nil); got != "wrong" {
					t.Fatalf("wrong code %d = %q", failures+1, got)
				}
				failures++
			}
		}

		token, _ := request("ana@example.com", right)
		if got := try(token, right, newHash(), nil); got != "locked" {
			t.Errorf("the right code after 20 wrong ones today = %q, want locked", got)
		}
	})

	t.Run("the cleanup deletes used and expired codes and ended windows", func(t *testing.T) {
		if _, err := database.Owner.Exec(ctx, "UPDATE rate_limits SET window_end = now() - interval '1 second'"); err != nil {
			t.Fatal(err)
		}
		if _, err := worker.PurgeExpiredSignIns(ctx); err != nil {
			t.Fatal(err)
		}

		var codes, limits int
		err := database.Owner.QueryRow(ctx, "SELECT (SELECT count(*) FROM email_codes WHERE used_at IS NOT NULL OR expires_at <= now()), (SELECT count(*) FROM rate_limits)").Scan(&codes, &limits)
		if err != nil || codes != 0 || limits != 0 {
			t.Errorf("after the cleanup: %d used or expired codes, %d rate-limit windows, %v; want none", codes, limits, err)
		}
	})
}

func sessionExists(t *testing.T, database *databasetest.Database, hash []byte) bool {
	t.Helper()

	var exists bool
	if err := database.Owner.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM sessions WHERE token_hash = $1)", hash).Scan(&exists); err != nil {
		t.Fatal(err)
	}

	return exists
}
