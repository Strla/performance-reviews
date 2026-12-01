// Package auth holds the parts of signing in that do not touch the database: random tokens and their hashes,
// sign-in links and codes, the session, passkey and email-code cookies, and what a request carries of them in
// its context.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"math/big"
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

// PasskeySignInLifetime is how long a passkey sign-in lasts, and how long the browser keeps its passkey sign-in
// token after the last sign-in it started.
const PasskeySignInLifetime = 5 * time.Minute

// PasskeySignInHash returns what the database stores a passkey sign-in under: the SHA-256 hash of the browser's
// passkey sign-in token and the sign-in's challenge. Every sign-in a browser starts shares its token, so a tab
// that starts one leaves another tab's open, and the challenge a passkey signed tells which one it finishes.
func PasskeySignInHash(token, challenge string) []byte {
	// Neither a token nor a challenge, both base64url, can contain the dot.
	sum := sha256.Sum256([]byte(token + "." + challenge))
	return sum[:]
}

// validToken reports whether token looks like one that NewToken makes.
func validToken(token string) bool {
	b, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(b) == 32
}

// Cookies makes the session cookie, and the cookie that ties a passkey sign-in to a browser, for the address
// the app is served at.
type Cookies struct {
	name          string
	ceremonyName  string
	emailCodeName string
	secure        bool
}

// NewCookies returns the cookie settings for appURL. Over HTTPS the cookies are named "__Host-session",
// "__Host-passkey" and "__Host-email-code", which browsers accept only with Secure, Path=/ and no Domain, so no
// other host can set or overwrite them. On http://localhost they are plain "session", "passkey" and
// "email-code" cookies without Secure, since Safari drops Secure cookies there.
func NewCookies(appURL *url.URL) Cookies {
	if appURL.Scheme == "https" {
		return Cookies{name: "__Host-session", ceremonyName: "__Host-passkey", emailCodeName: "__Host-email-code", secure: true}
	}

	return Cookies{name: "session", ceremonyName: "passkey", emailCodeName: "email-code"}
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

// PasskeySignIn returns a cookie that holds the browser's passkey sign-in token for as long as the sign-in it
// is sent with lasts, so the browser's sign-ins can be finished only in that browser.
func (c Cookies) PasskeySignIn(token string) *http.Cookie {
	return c.cookie(c.ceremonyName, token, int(PasskeySignInLifetime/time.Second))
}

// PasskeySignInToken returns the passkey sign-in token the request carries, if any, and only if NewToken could
// have made it: a value someone else chose never becomes a browser's token.
func (c Cookies) PasskeySignInToken(r *http.Request) (string, bool) {
	token, ok := value(r, c.ceremonyName)
	if !ok || !validToken(token) {
		return "", false
	}

	return token, true
}

// EmailCode returns a cookie that holds the token of a sign-in with an emailed code for as long as the code
// works, so the code works only in the browser that asked for it.
func (c Cookies) EmailCode(token string) *http.Cookie {
	return c.cookie(c.emailCodeName, token, int(EmailCodeLifetime/time.Second))
}

// EmailCodeToken returns the email-code sign-in token the request carries, if any.
func (c Cookies) EmailCodeToken(r *http.Request) (string, bool) {
	return value(r, c.emailCodeName)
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
	emailCodeKey     struct{}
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

// WithPasskeySignIn returns a context that carries the token of the request's passkey sign-in cookie.
func WithPasskeySignIn(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, passkeySignInKey{}, token)
}

// PasskeySignInFrom returns the browser's passkey sign-in token in ctx, if any.
func PasskeySignInFrom(ctx context.Context) (string, bool) {
	token, ok := ctx.Value(passkeySignInKey{}).(string)
	return token, ok
}

// WithEmailCode returns a context that carries the token hash of the request's email-code cookie.
func WithEmailCode(ctx context.Context, tokenHash []byte) context.Context {
	return context.WithValue(ctx, emailCodeKey{}, tokenHash)
}

// EmailCodeFrom returns the token hash of the email-code sign-in in ctx, if any.
func EmailCodeFrom(ctx context.Context) ([]byte, bool) {
	tokenHash, ok := ctx.Value(emailCodeKey{}).([]byte)
	return tokenHash, ok
}

// EmailCodeLifetime is how long a sign-in code sent by email works; the database sets the same expiry.
const EmailCodeLifetime = 10 * time.Minute

// SignInCodeLength is the number of digits in a sign-in code: a guess has a one in a million chance.
const SignInCodeLength = 6

// NewSignInCode returns a sign-in code of SignInCodeLength random digits.
func NewSignInCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}

	return fmt.Sprintf("%06d", n)
}

// SignInCodeHMAC returns what the database stores for code: its HMAC-SHA256, keyed by the app's secret, over
// the request's id and the code. Without the secret, the stored value tells nothing about the code, though a
// million guesses would find a plain hash of it.
func SignInCodeHMAC(secret []byte, requestID uuid.UUID, code string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write(requestID[:])
	mac.Write([]byte(code))
	return mac.Sum(nil)
}
