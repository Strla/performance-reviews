package oidc

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/strla/performance-reviews/internal/config"
	"github.com/strla/performance-reviews/internal/oidc/fakeprovider"
)

const tenant = "72f988bf-86f1-41af-91ab-2d7cd011db47"

var appURL = &url.URL{Scheme: "http", Host: "localhost:8080"}

func newProvider(t *testing.T, fake *fakeprovider.Provider, kind config.OIDCKind) *Provider {
	t.Helper()

	settings := config.OIDC{Issuer: fake.URL, ClientID: fakeprovider.ClientID, ClientSecret: fakeprovider.ClientSecret, Name: "Test", Kind: kind}
	switch kind {
	case config.OIDCGoogle:
		settings.GoogleDomain = "example.com"
	case config.OIDCEntra:
		settings.EntraTenant = tenant
	}

	return New(settings, appURL, nil)
}

// signIn runs a whole sign-in, as the browser and the app would, and returns what Finish returns.
func signIn(t *testing.T, p *Provider, fake *fakeprovider.Provider) (Account, error) {
	t.Helper()

	flow, err := p.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	back := fake.Authorize(t, flow.AuthURL)
	if back.Get("state") != flow.State {
		t.Fatalf("the provider sent back state %q, want %q", back.Get("state"), flow.State)
	}

	return p.Finish(t.Context(), back.Get("code"), flow.Verifier, flow.Nonce)
}

func TestStart(t *testing.T) {
	fake := fakeprovider.New(t)
	p := newProvider(t, fake, config.OIDCGoogle)

	first, err := p.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if first.State == second.State || first.Nonce == second.Nonce || first.Verifier == second.Verifier || first.State == first.Nonce {
		t.Errorf("two sign-ins share a state, nonce or verifier: %+v, %+v", first, second)
	}

	authURL, err := url.Parse(first.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	query := authURL.Query()
	for name, want := range map[string]string{
		"client_id":             fakeprovider.ClientID,
		"redirect_uri":          "http://localhost:8080/api/auth/oidc/callback",
		"response_type":         "code",
		"scope":                 "openid email",
		"state":                 first.State,
		"nonce":                 first.Nonce,
		"code_challenge_method": "S256",
		"hd":                    "example.com",
	} {
		if got := query.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if query.Get("code_challenge") == "" || query.Get("code_challenge") == first.Verifier {
		t.Errorf("code_challenge = %q, want the verifier's SHA-256", query.Get("code_challenge"))
	}
	if query.Has("client_secret") {
		t.Error("the address the browser goes to holds the client secret")
	}
}

func TestFinish(t *testing.T) {
	tests := []struct {
		name    string
		kind    config.OIDCKind
		account fakeprovider.Account
		want    Account
		wantErr error
	}{
		{
			name:    "a verified address",
			account: fakeprovider.Account{Subject: "ana", Email: " ana@example.com ", EmailVerified: true},
			want:    Account{Subject: "ana", Email: "ana@example.com", EmailTrusted: true},
		},
		{
			name:    "an address that is not verified",
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com"},
			want:    Account{Subject: "ana", Email: "ana@example.com"},
		},
		{
			name:    "no email_verified claim",
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", Claims: map[string]any{"email_verified": nil}},
			want:    Account{Subject: "ana", Email: "ana@example.com"},
		},
		{
			name:    "email_verified as a string",
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", Claims: map[string]any{"email_verified": "true"}},
			want:    Account{Subject: "ana", Email: "ana@example.com", EmailTrusted: true},
		},
		{
			name:    "an international domain in ASCII form",
			account: fakeprovider.Account{Subject: "ana", Email: "ana@xn--bcher-kva.de", EmailVerified: true},
			want:    Account{Subject: "ana", Email: "ana@bücher.de", EmailTrusted: true},
		},
		{
			name:    "a verified claim that is not an address",
			account: fakeprovider.Account{Subject: "ana", Email: "Ana <ana@example.com>", EmailVerified: true},
			want:    Account{Subject: "ana"},
		},
		{
			name:    "a verified claim without an address",
			account: fakeprovider.Account{Subject: "ana", EmailVerified: true, Claims: map[string]any{"email": nil}},
			want:    Account{Subject: "ana"},
		},
		{
			name:    "another sign-in's nonce",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"nonce": "another"}},
			wantErr: ErrNotVerified,
		},
		{
			name:    "no nonce",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"nonce": nil}},
			wantErr: ErrNotVerified,
		},
		{
			name:    "another issuer",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"iss": "https://elsewhere.example.com"}},
			wantErr: ErrNotVerified,
		},
		{
			name:    "for another app",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"aud": "another-app"}},
			wantErr: ErrNotVerified,
		},
		{
			name:    "for several apps, without naming this one as its party",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"aud": []string{fakeprovider.ClientID, "another-app"}}},
			wantErr: ErrNotVerified,
		},
		{
			name: "for several apps, issued to this one",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{
				"aud": []string{fakeprovider.ClientID, "another-app"}, "azp": fakeprovider.ClientID,
			}},
			want: Account{Subject: "ana"},
		},
		{
			name:    "issued to another app",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"azp": "another-app"}},
			wantErr: ErrNotVerified,
		},
		{
			name:    "expired",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}},
			wantErr: ErrNotVerified,
		},
		{
			name:    "no subject",
			account: fakeprovider.Account{Claims: map[string]any{"sub": nil}},
			wantErr: ErrNotVerified,
		},
		{
			name:    "Google: an account of the domain",
			kind:    config.OIDCGoogle,
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", EmailVerified: true, Claims: map[string]any{"hd": "Example.com"}},
			want:    Account{Subject: "ana", Email: "ana@example.com", EmailTrusted: true},
		},
		{
			name:    "Google: a personal account",
			kind:    config.OIDCGoogle,
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", EmailVerified: true},
			wantErr: ErrOutsideOrganization,
		},
		{
			name:    "Google: another domain's account",
			kind:    config.OIDCGoogle,
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", EmailVerified: true, Claims: map[string]any{"hd": "example.org"}},
			wantErr: ErrOutsideOrganization,
		},
		{
			name: "Entra: an address whose domain owner is verified",
			kind: config.OIDCEntra,
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", Claims: map[string]any{
				"tid": tenant, "xms_edov": true, "email_verified": nil,
			}},
			want: Account{Subject: "ana", Email: "ana@example.com", EmailTrusted: true},
		},
		{
			name: "Entra: email_verified alone does not count",
			kind: config.OIDCEntra,
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", EmailVerified: true, Claims: map[string]any{
				"tid": tenant,
			}},
			want: Account{Subject: "ana", Email: "ana@example.com"},
		},
		{
			name: "Entra: another tenant",
			kind: config.OIDCEntra,
			account: fakeprovider.Account{Subject: "ana", Email: "ana@example.com", Claims: map[string]any{
				"tid": "00000000-0000-0000-0000-000000000001", "xms_edov": true,
			}},
			wantErr: ErrOutsideOrganization,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := fakeprovider.New(t)
			kind := test.kind
			if kind == "" {
				kind = config.OIDCGeneric
			}
			p := newProvider(t, fake, kind)
			fake.SignInAs(test.account)

			got, err := signIn(t, p, fake)
			if test.wantErr != nil {
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("err = %v, want %v", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			test.want.Issuer = fake.URL
			if got != test.want {
				t.Errorf("account = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestFinishChecksTheCode(t *testing.T) {
	fake := fakeprovider.New(t)
	p := newProvider(t, fake, config.OIDCGeneric)

	flow, err := p.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	code := fake.Authorize(t, flow.AuthURL).Get("code")

	other, err := p.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Finish(t.Context(), code, other.Verifier, flow.Nonce); !errors.Is(err, ErrNotVerified) {
		t.Errorf("another sign-in's verifier: err = %v, want ErrNotVerified", err)
	}

	flow, err = p.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	code = fake.Authorize(t, flow.AuthURL).Get("code")
	if _, err := p.Finish(t.Context(), code, flow.Verifier, flow.Nonce); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Finish(t.Context(), code, flow.Verifier, flow.Nonce); !errors.Is(err, ErrNotVerified) {
		t.Errorf("the same code again: err = %v, want ErrNotVerified", err)
	}

	flow, err = p.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	code = fake.Authorize(t, flow.AuthURL).Get("code")
	fake.SetTokenStatus(http.StatusInternalServerError)
	if _, err := p.Finish(t.Context(), code, flow.Verifier, flow.Nonce); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a token endpoint that fails: err = %v, want ErrUnavailable", err)
	}
}

func TestClientSecretInTheBody(t *testing.T) {
	fake := fakeprovider.New(t)
	fake.SetAuthMethods("client_secret_post")
	p := newProvider(t, fake, config.OIDCGeneric)

	if _, err := signIn(t, p, fake); err != nil {
		t.Errorf("a provider that takes the secret only in the body: %v", err)
	}
}

func TestProviderDown(t *testing.T) {
	fake := fakeprovider.New(t)
	fake.SetDown(true)
	p := newProvider(t, fake, config.OIDCGeneric)
	now := time.Now()
	p.now = func() time.Time { return now }

	if _, err := p.Start(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("start while the provider is down: err = %v, want ErrUnavailable", err)
	}
	asked := fake.Requests()

	fake.SetDown(false)
	if _, err := p.Start(t.Context()); !errors.Is(err, ErrUnavailable) || fake.Requests() != asked {
		t.Errorf("start right after: err = %v with %d new requests, want ErrUnavailable without asking again", err, fake.Requests()-asked)
	}

	now = now.Add(retryDelay)
	if _, err := p.Start(t.Context()); err != nil {
		t.Errorf("start once the delay passed: %v", err)
	}
}

// The first request to need the provider reads its document for everyone, so its cancellation must not count as
// the provider being down.
func TestCancelledFirstRequest(t *testing.T) {
	fake := fakeprovider.New(t)
	p := newProvider(t, fake, config.OIDCGeneric)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Start(ctx); err != nil {
		t.Errorf("start with a cancelled request: %v, want the provider read anyway", err)
	}
}

func TestIssuerMismatchIsMisconfiguration(t *testing.T) {
	fake := fakeprovider.New(t)
	settings := config.OIDC{Issuer: fake.URL + "/", ClientID: fakeprovider.ClientID, ClientSecret: fakeprovider.ClientSecret, Kind: config.OIDCGeneric}
	p := New(settings, appURL, nil)

	if _, err := p.Start(t.Context()); !errors.Is(err, ErrMisconfigured) || errors.Is(err, ErrUnavailable) {
		t.Errorf("an issuer with a slash the provider does not have: err = %v, want ErrMisconfigured", err)
	}
}
