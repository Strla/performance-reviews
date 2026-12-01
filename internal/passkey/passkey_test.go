package passkey

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"
)

const appOrigin = "http://localhost:8080"

func newRelyingParty(t *testing.T) *RelyingParty {
	t.Helper()

	appURL, err := url.Parse(appOrigin)
	if err != nil {
		t.Fatal(err)
	}
	rp, err := NewRelyingParty(appURL)
	if err != nil {
		t.Fatal(err)
	}

	return rp
}

// browser is a browser with a software authenticator that holds one passkey for a site.
type browser struct {
	site          virtualwebauthn.RelyingParty
	authenticator virtualwebauthn.Authenticator
	credential    virtualwebauthn.Credential
}

func newBrowser(userHandle []byte, keyType virtualwebauthn.KeyType) *browser {
	return &browser{
		site: virtualwebauthn.RelyingParty{ID: "localhost", Name: displayName, Origin: appOrigin},
		authenticator: virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{
			UserHandle:     userHandle,
			BackupEligible: true,
			BackupState:    true,
			Transports:     []virtualwebauthn.Transport{virtualwebauthn.TransportInternal, virtualwebauthn.TransportHybrid},
		}),
		credential: virtualwebauthn.NewCredential(keyType),
	}
}

// create answers registration options as navigator.credentials.create() and toJSON() would.
func (b *browser) create(t *testing.T, options json.RawMessage) []byte {
	t.Helper()

	parsed, err := virtualwebauthn.ParseAttestationOptions(string(options))
	if err != nil {
		t.Fatal(err)
	}

	// The credProps extension's output, which the options ask for.
	authenticator := b.authenticator
	authenticator.Options.ClientExtensionResults = map[string]any{"credProps": map[string]any{"rk": true}}

	return []byte(virtualwebauthn.CreateAttestationResponse(b.site, authenticator, b.credential, *parsed))
}

// get answers sign-in options as navigator.credentials.get() and toJSON() would.
func (b *browser) get(t *testing.T, options json.RawMessage) []byte {
	t.Helper()

	parsed, err := virtualwebauthn.ParseAssertionOptions(string(options))
	if err != nil {
		t.Fatal(err)
	}

	return []byte(virtualwebauthn.CreateAssertionResponse(b.site, b.authenticator, b.credential, *parsed))
}

func account(userHandle []byte, existing ...[]byte) Account {
	return Account{UserHandle: userHandle, Email: "ana@example.com", Name: "Ana Horvat", Existing: existing}
}

// register adds a passkey from b, as the server would, and returns it.
func register(t *testing.T, rp *RelyingParty, b *browser, userHandle []byte) Credential {
	t.Helper()

	ceremony, err := rp.StartRegistration(account(userHandle))
	if err != nil {
		t.Fatal(err)
	}
	credential, err := rp.FinishRegistration(userHandle, ceremony.State, b.create(t, ceremony.PublicKey))
	if err != nil {
		t.Fatalf("finish registration: %v (%s)", err, DebugInfo(err))
	}

	return credential
}

// finder looks passkeys up the way the server does, by ID among those it stored.
func finder(userHandle []byte, stored ...Credential) func([]byte) (Stored, error) {
	return func(id []byte) (Stored, error) {
		for _, credential := range stored {
			if bytes.Equal(credential.ID, id) {
				return Stored{Credential: credential, UserHandle: userHandle}, nil
			}
		}
		return Stored{}, ErrUnknownPasskey
	}
}

func TestRegisterAndSignIn(t *testing.T) {
	for _, keyType := range []virtualwebauthn.KeyType{virtualwebauthn.KeyTypeEC2, virtualwebauthn.KeyTypeRSA} {
		t.Run(string(keyType), func(t *testing.T) {
			rp := newRelyingParty(t)
			userHandle := NewUserHandle()
			b := newBrowser(userHandle, keyType)

			registered := register(t, rp, b, userHandle)
			if !bytes.Equal(registered.ID, b.credential.ID) || len(registered.PublicKey) == 0 {
				t.Errorf("registered passkey %x, want the authenticator's %x with a public key", registered.ID, b.credential.ID)
			}
			if registered.Flags&0x1d != 0x1d {
				t.Errorf("flags %#x, want user present, user verified, backup eligible and backed up", registered.Flags)
			}
			if !slices.Equal(registered.Transports, []string{"internal", "hybrid"}) {
				t.Errorf("transports %q, want the authenticator's", registered.Transports)
			}
			if registered.AttestationFormat == "" || len(registered.AttestationObject) == 0 || len(registered.AttestationClientDataJSON) == 0 {
				t.Errorf("attestation %q, %d and %d bytes; want it kept", registered.AttestationFormat, len(registered.AttestationObject), len(registered.AttestationClientDataJSON))
			}

			b.credential.Counter = 7
			ceremony, err := rp.StartSignIn()
			if err != nil {
				t.Fatal(err)
			}
			used, err := rp.FinishSignIn(ceremony.State, b.get(t, ceremony.PublicKey), finder(userHandle, registered))
			if err != nil {
				t.Fatalf("sign in: %v (%s)", err, DebugInfo(err))
			}
			if !bytes.Equal(used.ID, registered.ID) || used.SignCount != 7 || used.CloneWarning {
				t.Errorf("used passkey %x with count %d and clone warning %v, want the registered one at 7 without a warning", used.ID, used.SignCount, used.CloneWarning)
			}
		})
	}
}

func TestOptions(t *testing.T) {
	rp := newRelyingParty(t)
	userHandle := NewUserHandle()
	existing := []byte("an existing passkey")

	registration, err := rp.StartRegistration(account(userHandle, existing))
	if err != nil {
		t.Fatal(err)
	}

	var options struct {
		RP                     struct{ ID, Name string }
		User                   struct{ ID, Name, DisplayName string }
		PubKeyCredParams       []struct{ Alg int }
		Timeout                int
		ExcludeCredentials     []struct{ ID string }
		AuthenticatorSelection struct {
			ResidentKey      string
			UserVerification string
		}
		Attestation string
		Extensions  map[string]any
	}
	if err := json.Unmarshal(registration.PublicKey, &options); err != nil {
		t.Fatal(err)
	}

	var algorithms []int
	for _, param := range options.PubKeyCredParams {
		algorithms = append(algorithms, param.Alg)
	}

	for _, check := range []struct {
		what      string
		got, want any
	}{
		{"relying party", options.RP.ID + " " + options.RP.Name, "localhost Performance Reviews"},
		{"user handle", options.User.ID, base64.RawURLEncoding.EncodeToString(userHandle)},
		{"user", options.User.Name + ", " + options.User.DisplayName, "ana@example.com, Ana Horvat"},
		{"algorithms", algorithms, []int{-7, -257}},
		{"timeout", options.Timeout, 300000},
		{"exclusions", len(options.ExcludeCredentials) == 1 && options.ExcludeCredentials[0].ID == base64.RawURLEncoding.EncodeToString(existing), true},
		{"resident key", options.AuthenticatorSelection.ResidentKey, "required"},
		{"user verification", options.AuthenticatorSelection.UserVerification, "required"},
		{"attestation", options.Attestation, "none"},
		{"credProps", options.Extensions["credProps"], true},
	} {
		if !jsonEqual(check.got, check.want) {
			t.Errorf("registration %s = %v, want %v", check.what, check.got, check.want)
		}
	}

	signIn, err := rp.StartSignIn()
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	if err := json.Unmarshal(signIn.PublicKey, &request); err != nil {
		t.Fatal(err)
	}
	if request["rpId"] != "localhost" || request["userVerification"] != "required" || request["allowCredentials"] != nil {
		t.Errorf("sign-in options %v, want rpId localhost, user verification required and no allowCredentials", request)
	}
	if challenge, err := base64.RawURLEncoding.DecodeString(signIn.Challenge); err != nil || len(challenge) != 32 || request["challenge"] != signIn.Challenge {
		t.Errorf("sign-in Challenge = %q, want the options' challenge %v, 32 bytes in base64url", signIn.Challenge, request["challenge"])
	}
}

func TestSignInChallenge(t *testing.T) {
	rp := newRelyingParty(t)
	b := newBrowser(NewUserHandle(), virtualwebauthn.KeyTypeEC2)

	first, err := rp.StartSignIn()
	if err != nil {
		t.Fatal(err)
	}
	second, err := rp.StartSignIn()
	if err != nil {
		t.Fatal(err)
	}
	if first.Challenge == second.Challenge {
		t.Fatalf("two sign-ins share the challenge %q", first.Challenge)
	}

	for _, ceremony := range []Ceremony{second, first} {
		if got, err := SignInChallenge(b.get(t, ceremony.PublicKey)); err != nil || got != ceremony.Challenge {
			t.Errorf("SignInChallenge = %q, %v; want the challenge of the sign-in answered, %q", got, err, ceremony.Challenge)
		}
	}

	for _, response := range []string{"", "not JSON", `{}`, `{"id": "x"}`} {
		if _, err := SignInChallenge([]byte(response)); !errors.Is(err, ErrUnreadable) {
			t.Errorf("SignInChallenge(%q): err = %v, want ErrUnreadable", response, err)
		}
	}
}

func jsonEqual(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

func TestSignInFailures(t *testing.T) {
	rp := newRelyingParty(t)
	userHandle := NewUserHandle()
	b := newBrowser(userHandle, virtualwebauthn.KeyTypeEC2)
	registered := register(t, rp, b, userHandle)

	errDatabase := errors.New("database is down")

	tests := []struct {
		name string
		// change alters the browser, the stored passkey or the ceremony before the sign-in; it may return a
		// response to send instead of the browser's.
		change func(t *testing.T, b *browser, stored *Credential, state *[]byte) []byte
		find   func(stored Credential) func([]byte) (Stored, error)
		want   error
	}{
		{
			name: "the user was not verified",
			change: func(_ *testing.T, b *browser, _ *Credential, _ *[]byte) []byte {
				b.authenticator.Options.UserNotVerified = true
				return nil
			},
			want: ErrNotVerified,
		},
		{
			name: "another origin",
			change: func(_ *testing.T, b *browser, _ *Credential, _ *[]byte) []byte {
				b.site.Origin = "http://localhost:5173"
				return nil
			},
			want: ErrNotVerified,
		},
		{
			name: "a passkey of another site",
			change: func(_ *testing.T, b *browser, _ *Credential, _ *[]byte) []byte {
				b.site.ID = "reviews.example.com"
				return nil
			},
			want: ErrNotVerified,
		},
		{
			name: "a response to another sign-in",
			change: func(t *testing.T, b *browser, _ *Credential, _ *[]byte) []byte {
				other, err := rp.StartSignIn()
				if err != nil {
					t.Fatal(err)
				}
				return b.get(t, other.PublicKey)
			},
			want: ErrNotVerified,
		},
		{
			name: "an expired sign-in",
			change: func(t *testing.T, _ *browser, _ *Credential, state *[]byte) []byte {
				var session map[string]any
				if err := json.Unmarshal(*state, &session); err != nil {
					t.Fatal(err)
				}
				session["expires"] = time.Now().Add(-time.Second).Format(time.RFC3339Nano)
				changed, err := json.Marshal(session)
				if err != nil {
					t.Fatal(err)
				}
				*state = changed
				return nil
			},
			want: ErrNotVerified,
		},
		{
			name: "the backup-eligible flag changed",
			change: func(_ *testing.T, b *browser, _ *Credential, _ *[]byte) []byte {
				b.authenticator.Options.BackupEligible = false
				b.authenticator.Options.BackupState = false
				return nil
			},
			want: ErrNotVerified,
		},
		{
			name: "the passkey belongs to someone else",
			change: func(_ *testing.T, b *browser, _ *Credential, _ *[]byte) []byte {
				b.authenticator.Options.UserHandle = NewUserHandle()
				return nil
			},
			want: ErrNotVerified,
		},
		{
			name: "another key under the passkey's ID",
			change: func(_ *testing.T, b *browser, _ *Credential, _ *[]byte) []byte {
				forged := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
				forged.ID = b.credential.ID
				b.credential = forged
				return nil
			},
			want: ErrNotVerified,
		},
		{
			name: "not a WebAuthn response",
			change: func(*testing.T, *browser, *Credential, *[]byte) []byte {
				return []byte(`{"id": "x"}`)
			},
			want: ErrUnreadable,
		},
		{
			name: "an unknown passkey",
			find: func(Credential) func([]byte) (Stored, error) {
				return finder(userHandle)
			},
			want: ErrUnknownPasskey,
		},
		{
			name: "the lookup fails",
			find: func(Credential) func([]byte) (Stored, error) {
				return func([]byte) (Stored, error) { return Stored{}, errDatabase }
			},
			want: errDatabase,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			browser := *b
			stored := registered

			ceremony, err := rp.StartSignIn()
			if err != nil {
				t.Fatal(err)
			}
			state := ceremony.State

			var response []byte
			if test.change != nil {
				response = test.change(t, &browser, &stored, &state)
			}
			if response == nil {
				response = browser.get(t, ceremony.PublicKey)
			}

			find := finder(userHandle, stored)
			if test.find != nil {
				find = test.find(stored)
			}

			_, err = rp.FinishSignIn(state, response, find)
			if !errors.Is(err, test.want) {
				t.Fatalf("err = %v, want %v", err, test.want)
			}
			if errors.Is(test.want, errDatabase) && errors.Is(err, ErrNotVerified) {
				t.Errorf("a failed lookup reads as a failed verification: %v", err)
			}
		})
	}
}

func TestRegistrationFailures(t *testing.T) {
	rp := newRelyingParty(t)

	tests := []struct {
		name   string
		change func(b *browser, userHandle *[]byte)
		want   error
	}{
		{name: "the user was not verified", change: func(b *browser, _ *[]byte) { b.authenticator.Options.UserNotVerified = true }, want: ErrNotVerified},
		{name: "another origin", change: func(b *browser, _ *[]byte) { b.site.Origin = "https://evil.example" }, want: ErrNotVerified},
		{name: "another person's registration", change: func(_ *browser, userHandle *[]byte) { *userHandle = NewUserHandle() }, want: ErrNotVerified},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			userHandle := NewUserHandle()
			b := newBrowser(userHandle, virtualwebauthn.KeyTypeEC2)

			ceremony, err := rp.StartRegistration(account(userHandle))
			if err != nil {
				t.Fatal(err)
			}

			finishHandle := userHandle
			test.change(b, &finishHandle)

			_, err = rp.FinishRegistration(finishHandle, ceremony.State, b.create(t, ceremony.PublicKey))
			if !errors.Is(err, test.want) {
				t.Fatalf("err = %v, want %v", err, test.want)
			}
		})
	}

	t.Run("not a WebAuthn response", func(t *testing.T) {
		ceremony, err := rp.StartRegistration(account(NewUserHandle()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rp.FinishRegistration(nil, ceremony.State, []byte("{}")); !errors.Is(err, ErrUnreadable) {
			t.Fatalf("err = %v, want %v", err, ErrUnreadable)
		}
	})
}

func TestRelyingPartyID(t *testing.T) {
	for _, test := range []struct {
		appURL  string
		want    string
		wantErr bool
	}{
		{appURL: "http://localhost:8080", want: "localhost"},
		{appURL: "https://reviews.example.com", want: "reviews.example.com"},
		{appURL: "https://Reviews.Example.com:8443", want: "reviews.example.com"},
		{appURL: "http://127.0.0.1:8080", wantErr: true},
	} {
		t.Run(test.appURL, func(t *testing.T) {
			appURL, err := url.Parse(test.appURL)
			if err != nil {
				t.Fatal(err)
			}

			rp, err := NewRelyingParty(appURL)
			if test.wantErr {
				if err == nil || !strings.Contains(err.Error(), "domain name") {
					t.Fatalf("err = %v, want one about a domain name", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if rp.ID() != test.want {
				t.Errorf("ID = %q, want %q", rp.ID(), test.want)
			}
		})
	}
}

func TestNewUserHandle(t *testing.T) {
	first, second := NewUserHandle(), NewUserHandle()
	if len(first) != 32 || bytes.Equal(first, second) {
		t.Errorf("handles %x and %x, want two different 32-byte handles", first, second)
	}
}
