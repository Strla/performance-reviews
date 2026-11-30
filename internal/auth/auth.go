// Package auth holds the parts of signing in that do not touch the database: random tokens and their hashes,
// sign-in links, the session and passkey sign-in cookies, and what a request carries of them in its context.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"time"
	"uuid"
)

// SessionLifetime is how long a session lasts at most; the database ends it then, and after 7 days without use.
const SessionLifetime = 30 * 24 * time.Hour

// NewToken returns a random token for a session cookie or a link, and its hash, which is all the database stores.
func NewToken() (token string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails: Read crashes the program rather than return an error

	token = base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token)
}

// HashToken returns the SHA-256 hash of a token, as the database stores it.
func HashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// SetupLink returns the link that opens the first-admin setup page with token.
func SetupLink(appURL *url.URL, token string) string {
	return link(appURL, "setup", token)
}

// SignInLink returns the link that opens the sign-in page with token.
func SignInLink(appURL *url.URL, token string) string {
	return link(appURL, "sign-in", token)
}

// link puts the token in the fragment, which browsers never send to a server, so it stays out of access logs
// and proxies; the page sends it in a POST request only when the person confirms.
func link(appURL *url.URL, page, token string) string {
	u := appURL.JoinPath(page)
	u.Fragment = "token=" + token

	return u.String()
}

// PasskeySignInLifetime is how long the cookie of a passkey sign-in lasts, as long as the sign-in itself.
const PasskeySignInLifetime = 5 * time.Minute

// Cookies makes the session cookie, and the cookie that ties a passkey sign-in to a browser, for the address
// the app is served at.
type Cookies struct {
	name         string
	ceremonyName string
	secure       bool
}

// NewCookies returns the cookie settings for appURL. Over HTTPS the cookies are named "__Host-session" and
// "__Host-passkey", which browsers accept only with Secure, Path=/ and no Domain, so no other host can set or
// overwrite them. On http://localhost they are plain "session" and "passkey" cookies without Secure, since
// Safari drops Secure cookies there.
func NewCookies(appURL *url.URL) Cookies {
	if appURL.Scheme == "https" {
		return Cookies{name: "__Host-session", ceremonyName: "__Host-passkey", secure: true}
	}

	return Cookies{name: "session", ceremonyName: "passkey"}
}

// Name returns the session cookie's name.
func (c Cookies) Name() string {
	return c.name
}

// Session returns a cookie that holds token for as long as a session can last.
func (c Cookies) Session(token string) *http.Cookie {
	return c.cookie(c.name, token, int(SessionLifetime/time.Second))
}

// Removal returns a cookie that makes the browser delete the session cookie.
func (c Cookies) Removal() *http.Cookie {
	return c.cookie(c.name, "", -1)
}

// Token returns the session token the request carries, if any.
func (c Cookies) Token(r *http.Request) (string, bool) {
	return value(r, c.name)
}

// PasskeySignIn returns a cookie that holds the token of a passkey sign-in for as long as the sign-in lasts, so
// it can be finished only in the browser that started it.
func (c Cookies) PasskeySignIn(token string) *http.Cookie {
	return c.cookie(c.ceremonyName, token, int(PasskeySignInLifetime/time.Second))
}

// PasskeySignInToken returns the passkey sign-in token the request carries, if any.
func (c Cookies) PasskeySignInToken(r *http.Request) (string, bool) {
	return value(r, c.ceremonyName)
}

func value(r *http.Request, name string) (string, bool) {
	cookie, err := r.Cookie(name)
	if err != nil || cookie.Value == "" {
		return "", false
	}

	return cookie.Value, true
}

// cookie is SameSite=Strict: browsers send it only with requests that start on the app's own pages, never
// with a request another site starts, which is the first defence against cross-site request forgery.
func (c Cookies) cookie(name, value string, maxAge int) *http.Cookie {
	//nolint:gosec // G124: Secure is off only for http://localhost (see NewCookies); config refuses other http.
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: http.SameSiteStrictMode,
	}
}

// Session is the session a request was made with.
type Session struct {
	// TokenHash identifies the session in the database.
	TokenHash []byte
	// PersonID is the signed-in person; it is the zero UUID until the session has been checked.
	PersonID uuid.UUID
}

type (
	sessionKey       struct{}
	passkeySignInKey struct{}
)

// WithSession returns a context that carries session.
func WithSession(ctx context.Context, session Session) context.Context {
	return context.WithValue(ctx, sessionKey{}, session)
}

// SessionFrom returns the session in ctx, if any.
func SessionFrom(ctx context.Context) (Session, bool) {
	session, ok := ctx.Value(sessionKey{}).(Session)
	return session, ok
}

// WithPasskeySignIn returns a context that carries the token hash of the request's passkey sign-in cookie.
func WithPasskeySignIn(ctx context.Context, tokenHash []byte) context.Context {
	return context.WithValue(ctx, passkeySignInKey{}, tokenHash)
}

// PasskeySignInFrom returns the token hash of the passkey sign-in in ctx, if any.
func PasskeySignInFrom(ctx context.Context) ([]byte, bool) {
	tokenHash, ok := ctx.Value(passkeySignInKey{}).([]byte)
	return tokenHash, ok
}
