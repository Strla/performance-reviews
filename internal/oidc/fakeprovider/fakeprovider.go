// Package fakeprovider is an OpenID Connect provider for tests. It signs every sign-in in at once, as the account
// the test chose, and checks the token request as a real provider would: the client, the redirect address, and
// the PKCE verifier against the challenge. Tests can make it send a token that is wrong in some way, refuse a
// sign-in, or be down. go-oidc's oidctest serves its keys and signs its tokens.
package fakeprovider

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
)

// The app's registration at the provider.
const (
	ClientID     = "performance-reviews"
	ClientSecret = "client-secret"
)

const keyID = "test-key"

// Account is who the next sign-in signs in as. Claims are added to the ID token's claims and replace those the
// provider sets (iss, sub, aud, exp, iat, nonce, email, email_verified); a nil value removes a claim.
type Account struct {
	Subject       string
	Email         string
	EmailVerified bool
	Claims        map[string]any
}

// Provider is a running fake provider.
type Provider struct {
	// URL is the provider's issuer and base address.
	URL string

	keys *oidctest.Server
	mux  *http.ServeMux

	mu sync.Mutex
	// account is who signs in next.
	account Account
	// authMethods are the ways to send the client secret that the discovery document lists and /token takes.
	authMethods []string
	denied      string
	down        bool
	tokenStatus int
	issParam    string
	grants      map[string]*grant
	requests    int
}

type grant struct {
	redirectURI string
	challenge   string
	nonce       string
	account     Account
	used        bool
}

var (
	keyOnce sync.Once
	key     *rsa.PrivateKey
)

// New starts a provider that signs everyone in as ana@example.com, with a verified address, until the test says
// otherwise; it stops when the test ends.
func New(t testing.TB) *Provider {
	t.Helper()

	keyOnce.Do(func() {
		var err error
		if key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})

	p := &Provider{
		keys:        &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: keyID, Algorithm: gooidc.RS256}}},
		mux:         http.NewServeMux(),
		account:     Account{Subject: "ana", Email: "ana@example.com", EmailVerified: true},
		authMethods: []string{"client_secret_basic", "client_secret_post"},
		grants:      map[string]*grant{},
	}
	p.mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	p.mux.Handle("GET /keys", p.keys)
	p.mux.HandleFunc("GET /auth", p.authorize)
	p.mux.HandleFunc("POST /token", p.token)

	server := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(server.Close)
	p.URL = server.URL
	p.keys.SetIssuer(server.URL)

	return p
}

// SignInAs makes the next sign-ins sign in as account.
func (p *Provider) SignInAs(account Account) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.account = account
}

// SetAuthMethods sets how the provider takes the client secret, as its discovery document lists them:
// "client_secret_basic" (the Authorization header) and "client_secret_post" (the request body).
func (p *Provider) SetAuthMethods(methods ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.authMethods = methods
}

// Deny makes the provider send the browser back with the error code, such as "access_denied", as when the
// person cancels; "" lets them sign in again.
func (p *Provider) Deny(code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.denied = code
}

// SetDown makes every request to the provider fail with 503, or work again.
func (p *Provider) SetDown(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = down
}

// SetTokenStatus makes the token endpoint answer with status and an OAuth error, such as 500; 0 makes it work.
func (p *Provider) SetTokenStatus(status int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokenStatus = status
}

// SetIssParameter makes the provider add iss to the address it sends the browser back to (RFC 9207); "" leaves
// it out.
func (p *Provider) SetIssParameter(iss string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.issParam = iss
}

// Requests returns how many requests the provider has had.
func (p *Provider) Requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests
}

// Authorize opens authURL as the browser would and returns the query the provider sends the browser back to
// the app with: code and state, or error and state.
func (p *Provider) Authorize(t testing.TB, authURL string) url.Values {
	t.Helper()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, authURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()

	location, err := response.Location()
	if err != nil {
		t.Fatalf("the provider answered %s without sending the browser back: %v", response.Status, err)
	}

	return location.Query()
}

func (p *Provider) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.requests++
	down := p.down
	p.mu.Unlock()

	if down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	p.mux.ServeHTTP(w, r)
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	methods := p.authMethods
	p.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                p.URL,
		"authorization_endpoint":                p.URL + "/auth",
		"token_endpoint":                        p.URL + "/token",
		"jwks_uri":                              p.URL + "/keys",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{gooidc.RS256},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": methods,
	})
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	redirect, err := url.Parse(query.Get("redirect_uri"))
	switch {
	case err != nil || !redirect.IsAbs():
		http.Error(w, "redirect_uri must be an absolute URL", http.StatusBadRequest)
		return
	case query.Get("response_type") != "code", query.Get("client_id") != ClientID:
		http.Error(w, "response_type must be code, for this client", http.StatusBadRequest)
		return
	case query.Get("code_challenge_method") != "S256", query.Get("code_challenge") == "":
		http.Error(w, "an S256 code challenge is required", http.StatusBadRequest)
		return
	}

	p.mu.Lock()
	back := url.Values{"state": {query.Get("state")}}
	if p.issParam != "" {
		back.Set("iss", p.issParam)
	}
	if p.denied != "" {
		back.Set("error", p.denied)
	} else {
		code := rand.Text()
		p.grants[code] = &grant{
			redirectURI: redirect.String(),
			challenge:   query.Get("code_challenge"),
			nonce:       query.Get("nonce"),
			account:     p.account,
		}
		back.Set("code", code)
	}
	p.mu.Unlock()

	redirect.RawQuery = back.Encode()
	// Sending the browser to the app's redirect address is what a provider does; this one runs only in tests.
	http.Redirect(w, r, redirect.String(), http.StatusFound) //nolint:gosec // G710: see above.
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.tokenStatus != 0 {
		writeJSON(w, p.tokenStatus, map[string]string{"error": "server_error"})
		return
	}
	if !p.clientAuthenticated(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}

	g, ok := p.grants[r.PostForm.Get("code")]
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || g.used || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("redirect_uri") != g.redirectURI ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	g.used = true

	now := time.Now()
	claims := map[string]any{
		"iss":            p.URL,
		"sub":            g.account.Subject,
		"aud":            ClientID,
		"exp":            now.Add(time.Hour).Unix(),
		"iat":            now.Unix(),
		"nonce":          g.nonce,
		"email":          g.account.Email,
		"email_verified": g.account.EmailVerified,
	}
	maps.Copy(claims, g.account.Claims)
	maps.DeleteFunc(claims, func(_ string, value any) bool { return value == nil })

	raw, err := json.Marshal(claims)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": rand.Text(),
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     oidctest.SignIDToken(key, keyID, gooidc.RS256, string(raw)),
	})
}

// clientAuthenticated reports whether the request names the client and its secret in a way the provider takes.
func (p *Provider) clientAuthenticated(r *http.Request) bool {
	basic := false
	post := false
	for _, method := range p.authMethods {
		basic = basic || method == "client_secret_basic"
		post = post || method == "client_secret_post"
	}

	if id, secret, ok := r.BasicAuth(); ok {
		return basic && id == ClientID && secret == ClientSecret
	}

	return post && r.PostForm.Get("client_id") == ClientID && r.PostForm.Get("client_secret") == ClientSecret
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
