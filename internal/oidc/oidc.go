// Package oidc signs people in with the identity provider the app is set up with, through OpenID Connect: the
// authorization code flow with PKCE, a state and a nonce, on go-oidc and x/oauth2. It keeps no state of its own:
// Start returns what the caller keeps until the provider sends the browser back, and Finish checks the
// provider's answer against it.
package oidc

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/strla/performance-reviews/internal/config"
	"github.com/strla/performance-reviews/internal/emailaddress"
)

var (
	// ErrUnavailable means the provider could not be reached, or answered with a server error.
	ErrUnavailable = errors.New("the identity provider cannot be reached")
	// ErrNotVerified means the provider's answer failed a check: the code was refused, or the ID token has a
	// wrong signature, issuer, audience, nonce or expiry.
	ErrNotVerified = errors.New("the identity provider's answer is not valid")
	// ErrOutsideOrganization means the account does not belong to the organization's Google Workspace domain or
	// Entra tenant.
	ErrOutsideOrganization = errors.New("the account is not in the organization's domain or tenant")
	// ErrMisconfigured means the provider answered, but not as OIDC_ISSUER says it should: its discovery document
	// names another issuer. Asking again does not help; the setting needs fixing.
	ErrMisconfigured = errors.New("the identity provider does not match OIDC_ISSUER")
)

const (
	// requestTimeout limits each request to the provider.
	requestTimeout = 10 * time.Second
	// retryDelay is how long the provider is not asked again after it could not be reached, so that a provider
	// that is down does not slow every sign-in.
	retryDelay = 10 * time.Second
)

// CallbackPath is where the provider sends the browser back to; the app's registration at the provider must
// name APP_URL followed by it.
const CallbackPath = "/api/auth/oidc/callback"

// Provider is the identity provider people sign in with. It reads the provider's discovery document on first
// use, not when it is made, so the app starts while the provider is down.
type Provider struct {
	settings    config.OIDC
	redirectURL string
	client      *http.Client
	now         func() time.Time

	mu          sync.Mutex
	found       *discovered
	lastAttempt time.Time
	lastErr     error
}

type discovered struct {
	oauth    oauth2.Config
	verifier *gooidc.IDTokenVerifier
}

// New returns the provider described by settings, for the app at appURL. client makes the requests to the
// provider; nil means one with a 10-second timeout.
func New(settings config.OIDC, appURL *url.URL, client *http.Client) *Provider {
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}

	return &Provider{
		settings:    settings,
		redirectURL: appURL.JoinPath(CallbackPath).String(),
		client:      client,
		now:         time.Now,
	}
}

// Name is what the sign-in button calls the provider.
func (p *Provider) Name() string {
	return p.settings.Name
}

// Discover reads the provider's discovery document, if it has not been read yet, and reports whether the
// provider could be reached.
func (p *Provider) Discover(ctx context.Context) error {
	_, err := p.discover(ctx)
	return err
}

func (p *Provider) discover(ctx context.Context) (*discovered, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.found != nil {
		return p.found, nil
	}
	if !p.lastAttempt.IsZero() && p.now().Sub(p.lastAttempt) < retryDelay {
		return nil, p.lastErr
	}
	p.lastAttempt = p.now()

	// The first request to need the provider reads its document for everyone after it, so its cancellation must
	// not count as the provider being down; the client's timeout still limits the reading.
	found, err := p.read(gooidc.ClientContext(context.WithoutCancel(ctx), p.client))
	if _, mismatch := errors.AsType[*gooidc.IssuerMismatchError](err); mismatch {
		p.lastErr = fmt.Errorf("%w: %w", ErrMisconfigured, err)
		return nil, p.lastErr
	}
	if err != nil {
		p.lastErr = fmt.Errorf("%w: %w", ErrUnavailable, err)
		return nil, p.lastErr
	}

	p.found = found
	return found, nil
}

func (p *Provider) read(ctx context.Context) (*discovered, error) {
	provider, err := gooidc.NewProvider(ctx, p.settings.Issuer)
	if err != nil {
		return nil, fmt.Errorf("read the discovery document of %s: %w", p.settings.Issuer, err)
	}

	var metadata struct {
		AuthMethods []string `json:"token_endpoint_auth_methods_supported"`
	}
	if err := provider.Claims(&metadata); err != nil {
		return nil, fmt.Errorf("read the discovery document of %s: %w", p.settings.Issuer, err)
	}

	// The client secret goes in the Authorization header, the default when a provider lists nothing, unless the
	// provider only takes it in the request body. Left to guess, x/oauth2 would send a refused code again.
	endpoint := provider.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInHeader
	if len(metadata.AuthMethods) > 0 && !slices.Contains(metadata.AuthMethods, "client_secret_basic") &&
		slices.Contains(metadata.AuthMethods, "client_secret_post") {
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}

	return &discovered{
		oauth: oauth2.Config{
			ClientID:     p.settings.ClientID,
			ClientSecret: p.settings.ClientSecret,
			Endpoint:     endpoint,
			RedirectURL:  p.redirectURL,
			Scopes:       []string{gooidc.ScopeOpenID, "email"},
		},
		verifier: provider.Verifier(&gooidc.Config{ClientID: p.settings.ClientID, Now: p.now}),
	}, nil
}

// Flow is a sign-in started with the provider: the browser goes to AuthURL, and the server keeps State, Nonce
// and Verifier until the provider sends the browser back.
type Flow struct {
	AuthURL string
	// State comes back with the browser and names the flow.
	State string
	// Nonce must come back inside the ID token.
	Nonce string
	// Verifier is the PKCE code verifier, which only the server that started the flow can send with the code.
	Verifier string
}

// Start begins a sign-in with the provider.
func (p *Provider) Start(ctx context.Context) (Flow, error) {
	found, err := p.discover(ctx)
	if err != nil {
		return Flow{}, err
	}

	flow := Flow{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier()}
	options := []oauth2.AuthCodeOption{gooidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)}
	if p.settings.Kind == config.OIDCGoogle {
		// Only a hint for Google's account chooser: Finish checks the token's hd claim.
		options = append(options, oauth2.SetAuthURLParam("hd", p.settings.GoogleDomain))
	}
	flow.AuthURL = found.oauth.AuthCodeURL(flow.State, options...)

	return flow, nil
}

// Account is who signed in at the provider.
type Account struct {
	// Issuer and Subject identify the account for good; Issuer is the configured issuer.
	Issuer  string
	Subject string
	// Email is the account's address, or "" when the token has none.
	Email string
	// EmailTrusted says the provider vouches that Email is the account holder's: Google verified it, Entra
	// verified the owner of its domain (xms_edov), or another provider says email_verified.
	EmailTrusted bool
}

// claims are the ID token's claims that Finish reads besides those go-oidc checks.
type claims struct {
	Email               string `json:"email"`
	EmailVerified       flag   `json:"email_verified"`
	HostedDomain        string `json:"hd"`
	Tenant              string `json:"tid"`
	EmailDomainVerified flag   `json:"xms_edov"`
	AuthorizedParty     string `json:"azp"`
}

// Finish exchanges code for the provider's tokens, sending verifier, and checks the ID token: its signature,
// issuer, audience and expiry, that it carries nonce, and that the account belongs to the organization's Google
// Workspace domain or Entra tenant. It returns ErrUnavailable when the provider cannot be reached,
// ErrNotVerified when a check fails, and ErrOutsideOrganization for an account from elsewhere.
func (p *Provider) Finish(ctx context.Context, code, verifier, nonce string) (Account, error) {
	found, err := p.discover(ctx)
	if err != nil {
		return Account{}, err
	}

	ctx = gooidc.ClientContext(ctx, p.client)
	token, err := found.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		if retrieveErr, ok := errors.AsType[*oauth2.RetrieveError](err); ok && retrieveErr.Response != nil &&
			retrieveErr.Response.StatusCode < http.StatusInternalServerError {
			return Account{}, fmt.Errorf("%w: the provider refused the code: %w", ErrNotVerified, err)
		}
		return Account{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return Account{}, fmt.Errorf("%w: the provider sent no ID token", ErrNotVerified)
	}

	idToken, err := found.verifier.Verify(ctx, raw)
	if err != nil {
		return Account{}, fmt.Errorf("%w: %w", ErrNotVerified, err)
	}
	// go-oidc leaves the nonce to the caller (OpenID Connect Core 1.0, 3.1.3.7, step 11).
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return Account{}, fmt.Errorf("%w: the ID token's nonce is not this sign-in's", ErrNotVerified)
	}

	var c claims
	if err := idToken.Claims(&c); err != nil {
		return Account{}, fmt.Errorf("%w: read the ID token's claims: %w", ErrNotVerified, err)
	}
	// A token for several audiences must name this app as the party it was issued to (steps 4 and 5).
	if (len(idToken.Audience) > 1 || c.AuthorizedParty != "") && c.AuthorizedParty != p.settings.ClientID {
		return Account{}, fmt.Errorf("%w: the ID token was issued to %q", ErrNotVerified, c.AuthorizedParty)
	}
	if idToken.Subject == "" {
		return Account{}, fmt.Errorf("%w: the ID token has no subject", ErrNotVerified)
	}

	// An address that is not one links no account, as no address does.
	email, _ := emailaddress.Normalize(c.Email)
	account := Account{Issuer: p.settings.Issuer, Subject: idToken.Subject, Email: email}
	switch p.settings.Kind {
	case config.OIDCGoogle:
		if !strings.EqualFold(c.HostedDomain, p.settings.GoogleDomain) {
			return Account{}, fmt.Errorf("%w: the Google account's domain is %q", ErrOutsideOrganization, c.HostedDomain)
		}
		account.EmailTrusted = bool(c.EmailVerified)
	case config.OIDCEntra:
		if !strings.EqualFold(c.Tenant, p.settings.EntraTenant) {
			return Account{}, fmt.Errorf("%w: the Microsoft account's tenant is %q", ErrOutsideOrganization, c.Tenant)
		}
		account.EmailTrusted = bool(c.EmailDomainVerified)
	default:
		account.EmailTrusted = bool(c.EmailVerified)
	}
	account.EmailTrusted = account.EmailTrusted && account.Email != ""

	return account, nil
}

// flag is a claim that says yes or no. Providers send JSON true, and some the string "true"; anything else,
// missing included, is no.
type flag bool

// UnmarshalJSON implements json.Unmarshaler.
func (f *flag) UnmarshalJSON(data []byte) error {
	switch strings.ToLower(string(data)) {
	case "true", `"true"`:
		*f = true
	default:
		*f = false
	}

	return nil
}

// Issuer is the provider's issuer, as configured.
func (p *Provider) Issuer() string {
	return p.settings.Issuer
}
