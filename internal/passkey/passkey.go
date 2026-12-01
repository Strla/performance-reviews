// Package passkey runs the two WebAuthn ceremonies, adding a passkey and signing in with one, on top of
// go-webauthn. It keeps no state: each ceremony's first step returns the options for the browser and a State
// that the caller stores until the second step, and nothing here touches the database.
package passkey

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
)

// CeremonyLifetime is how long a person has to finish a ceremony; browsers get it as the timeout.
const CeremonyLifetime = 5 * time.Minute

// displayName is the name browsers may show when they create a passkey.
const displayName = "Performance Reviews"

var (
	// ErrUnreadable means a browser's response is not a WebAuthn response at all.
	ErrUnreadable = errors.New("the passkey response cannot be read")
	// ErrNotVerified means a response failed verification: a wrong challenge, origin or signature, no user
	// verification, an expired ceremony, and the like.
	ErrNotVerified = errors.New("the passkey response is not valid")
	// ErrUnknownPasskey means no active person has the passkey a sign-in used. Lookup functions return it too.
	ErrUnknownPasskey = errors.New("unknown passkey")
)

// algorithms are the only signature algorithms a new passkey may use: ES256, which every platform authenticator
// offers, and RS256, which Windows Hello uses. Browsers warn when a site asks for neither of the two, and leaving
// out EdDSA keeps clear of go-webauthn's Ed25519 small-order key flaw, fixed after v0.18.2 (go-webauthn #840).
var algorithms = []protocol.CredentialParameter{
	{Type: protocol.PublicKeyCredentialType, Algorithm: webauthncose.AlgES256},
	{Type: protocol.PublicKeyCredentialType, Algorithm: webauthncose.AlgRS256},
}

// RelyingParty is the app, as WebAuthn calls a site that people sign in to.
type RelyingParty struct {
	webauthn *webauthn.WebAuthn
}

// NewRelyingParty returns the relying party for appURL. Passkeys belong to its host name, their relying party
// ID, so they keep working when only the port or the scheme changes, and stop working when the host name does.
// Browsers allow passkeys only on a domain name, not on an IP address.
func NewRelyingParty(appURL *url.URL) (*RelyingParty, error) {
	w, err := webauthn.New(&webauthn.Config{
		RPID:                  strings.ToLower(appURL.Hostname()),
		RPDisplayName:         displayName,
		RPOrigins:             []string{appURL.Scheme + "://" + appURL.Host},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: CeremonyLifetime, TimeoutUVD: CeremonyLifetime},
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: CeremonyLifetime, TimeoutUVD: CeremonyLifetime},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("passkeys need APP_URL to have a domain name, such as localhost or reviews.example.com: %w", err)
	}

	return &RelyingParty{webauthn: w}, nil
}

// ID returns the relying party ID that new passkeys are bound to.
func (rp *RelyingParty) ID() string {
	return rp.webauthn.Config.RPID
}

// Ceremony is the first step of a ceremony: PublicKey goes to the browser, State stays on the server until the
// second step.
type Ceremony struct {
	// PublicKey is a PublicKeyCredentialCreationOptionsJSON or PublicKeyCredentialRequestOptionsJSON, what
	// PublicKeyCredential.parseCreationOptionsFromJSON and parseRequestOptionsFromJSON take.
	PublicKey json.RawMessage
	// Challenge is the ceremony's random challenge in base64url, as the browser's response repeats it.
	Challenge string
	// State holds the challenge and what else the second step checks, as JSON.
	State []byte
}

// Account is the person a passkey is added for.
type Account struct {
	// UserHandle identifies the person to authenticators; random, and the same for all their passkeys.
	UserHandle []byte
	// Email is what a passkey manager shows as the account name.
	Email string
	// Name is what a passkey manager may show next to it.
	Name string
	// Existing are the IDs of the person's passkeys, which an authenticator that holds one of them refuses to
	// add another for.
	Existing [][]byte
}

// StartRegistration starts adding a passkey for account.
func (rp *RelyingParty) StartRegistration(account Account) (Ceremony, error) {
	exclusions := make([]protocol.CredentialDescriptor, 0, len(account.Existing))
	for _, id := range account.Existing {
		exclusions = append(exclusions, protocol.CredentialDescriptor{Type: protocol.PublicKeyCredentialType, CredentialID: id})
	}

	creation, session, err := rp.webauthn.BeginRegistration(newUser(account.UserHandle, account.Email, account.Name),
		webauthn.WithCredentialParameters(algorithms),
		webauthn.WithExclusions(exclusions),
		webauthn.WithExtensions(webauthn.WithExtensionCredProps()),
	)
	if err != nil {
		return Ceremony{}, fmt.Errorf("start adding a passkey: %w", err)
	}

	return newCeremony(creation.Response, session)
}

// FinishRegistration verifies the browser's response, a RegistrationResponseJSON from
// PublicKeyCredential.toJSON(), against the State of the ceremony StartRegistration started for the person
// with userHandle, and returns the new passkey.
func (rp *RelyingParty) FinishRegistration(userHandle, state, response []byte) (Credential, error) {
	session, err := readState(state)
	if err != nil {
		return Credential{}, err
	}

	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return Credential{}, fmt.Errorf("%w: %w", ErrUnreadable, err)
	}

	credential, err := rp.webauthn.CreateCredential(newUser(userHandle, "", ""), session, parsed)
	if err != nil {
		return Credential{}, fmt.Errorf("%w: %w", ErrNotVerified, err)
	}

	return fromLibrary(credential), nil
}

// StartSignIn starts a sign-in with any passkey for this app: the browser lets the person pick one.
func (rp *RelyingParty) StartSignIn() (Ceremony, error) {
	assertion, session, err := rp.webauthn.BeginDiscoverableLogin()
	if err != nil {
		return Ceremony{}, fmt.Errorf("start a passkey sign-in: %w", err)
	}

	return newCeremony(assertion.Response, session)
}

// SignInChallenge returns the challenge that a browser's sign-in response, an AuthenticationResponseJSON, says
// it answers, which tells the caller the State of which ceremony to pass to FinishSignIn. It verifies nothing:
// FinishSignIn checks the challenge against that State, with the rest of the response.
func SignInChallenge(response []byte) (string, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnreadable, err)
	}

	return parsed.Response.CollectedClientData.Challenge, nil
}

// Stored is a passkey as stored, found by its ID during a sign-in.
type Stored struct {
	Credential
	// UserHandle is the user handle of the passkey's person.
	UserHandle []byte
}

// FinishSignIn verifies the browser's response, an AuthenticationResponseJSON from
// PublicKeyCredential.toJSON(), against the State of the ceremony StartSignIn started, and returns the passkey
// with its use recorded: the new signature counter, a clone warning, and the flags of this use. find looks up a
// passkey by its ID and returns ErrUnknownPasskey when there is none; FinishSignIn returns that error as is, and
// any other error from find wrapped.
func (rp *RelyingParty) FinishSignIn(state, response []byte, find func(id []byte) (Stored, error)) (Credential, error) {
	session, err := readState(state)
	if err != nil {
		return Credential{}, err
	}

	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return Credential{}, fmt.Errorf("%w: %w", ErrUnreadable, err)
	}

	var findErr error
	handler := func(rawID, _ []byte) (webauthn.User, error) {
		stored, err := find(rawID)
		if err != nil {
			findErr = err
			return nil, err
		}

		// go-webauthn checks the response's user handle against this one.
		user := newUser(stored.UserHandle, "", "")
		user.credentials = []webauthn.Credential{stored.toLibrary()}
		return user, nil
	}

	_, credential, err := rp.webauthn.ValidatePasskeyLogin(handler, session, parsed)
	switch {
	case errors.Is(findErr, ErrUnknownPasskey):
		return Credential{}, ErrUnknownPasskey
	case findErr != nil:
		return Credential{}, fmt.Errorf("find the passkey: %w", findErr)
	case err != nil:
		return Credential{}, fmt.Errorf("%w: %w", ErrNotVerified, err)
	}

	return fromLibrary(credential), nil
}

// DebugInfo returns what go-webauthn adds for developers to the error of a failed response, for the log, or ""
// when it adds nothing.
func DebugInfo(err error) string {
	if protocolErr, ok := errors.AsType[*protocol.Error](err); ok {
		return protocolErr.DevInfo
	}

	return ""
}

// NewUserHandle returns a new random user handle: 32 bytes, as the WebAuthn specification recommends, and no
// personal data, as it requires.
func NewUserHandle() []byte {
	handle := make([]byte, 32)
	_, _ = rand.Read(handle) // never fails: Read crashes the program rather than return an error

	return handle
}

func newCeremony(publicKey any, session *webauthn.SessionData) (Ceremony, error) {
	publicKeyJSON, err := json.Marshal(publicKey)
	if err != nil {
		return Ceremony{}, fmt.Errorf("encode the passkey options: %w", err)
	}

	state, err := json.Marshal(session)
	if err != nil {
		return Ceremony{}, fmt.Errorf("encode the passkey ceremony: %w", err)
	}

	return Ceremony{PublicKey: publicKeyJSON, Challenge: session.Challenge, State: state}, nil
}

func readState(state []byte) (webauthn.SessionData, error) {
	var session webauthn.SessionData
	if err := json.Unmarshal(state, &session); err != nil {
		return webauthn.SessionData{}, fmt.Errorf("read the passkey ceremony: %w", err)
	}

	return session, nil
}

// user is a person as go-webauthn sees one.
type user struct {
	handle      []byte
	name        string
	displayName string
	credentials []webauthn.Credential
}

func newUser(handle []byte, name, displayName string) *user {
	return &user{handle: handle, name: name, displayName: displayName}
}

func (u *user) WebAuthnID() []byte                         { return u.handle }
func (u *user) WebAuthnName() string                       { return u.name }
func (u *user) WebAuthnDisplayName() string                { return u.displayName }
func (u *user) WebAuthnCredentials() []webauthn.Credential { return u.credentials }
