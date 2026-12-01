package auth

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"uuid"
)

func TestNewToken(t *testing.T) {
	first, firstHash := NewToken()
	second, _ := NewToken()

	if len(first) != 43 || first == second {
		t.Errorf("tokens %q and %q, want two different 43-character tokens (32 bytes)", first, second)
	}
	if strings.ContainsAny(first, "+/=") {
		t.Errorf("token %q is not URL-safe", first)
	}
	if !bytes.Equal(firstHash, HashToken(first)) || len(firstHash) != 32 {
		t.Errorf("hash = %x, want the 32-byte SHA-256 of the token", firstHash)
	}
}

func TestLinks(t *testing.T) {
	appURL, err := url.Parse("https://reviews.example.com")
	if err != nil {
		t.Fatal(err)
	}

	if got, want := SetupLink(appURL, "abc"), "https://reviews.example.com/setup#token=abc"; got != want {
		t.Errorf("SetupLink = %q, want %q", got, want)
	}
	if got, want := SignInLink(appURL, "abc"), "https://reviews.example.com/sign-in#token=abc"; got != want {
		t.Errorf("SignInLink = %q, want %q", got, want)
	}
}

func TestPasskeySignInHash(t *testing.T) {
	token, _ := NewToken()
	other, _ := NewToken()

	hash := PasskeySignInHash(token, "challenge")
	if len(hash) != 32 || !bytes.Equal(hash, PasskeySignInHash(token, "challenge")) {
		t.Errorf("hash = %x, want the same 32 bytes every time", hash)
	}
	if bytes.Equal(hash, PasskeySignInHash(other, "challenge")) {
		t.Error("two browsers' sign-ins with one challenge share a hash")
	}
	if bytes.Equal(hash, PasskeySignInHash(token, "another challenge")) {
		t.Error("one browser's two sign-ins share a hash")
	}
	if bytes.Equal(hash, HashToken(token)) {
		t.Error("the sign-in's hash is the token's alone")
	}
}

func TestPasskeySignInToken(t *testing.T) {
	appURL, err := url.Parse("http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	cookies := NewCookies(appURL)
	token, _ := NewToken()

	tests := []struct {
		cookie string
		want   string
	}{
		{cookie: "passkey=" + token, want: token},
		{cookie: ""},
		{cookie: "passkey="},
		{cookie: "passkey=chosen-by-someone-else"},
		{cookie: "passkey=" + token[:42]},
		{cookie: "passkey=" + token + "A"},
		{cookie: "passkey=" + strings.Repeat("+", 43)},
		{cookie: "session=" + token},
	}

	for _, test := range tests {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost:8080/api/auth/passkey", nil)
		if err != nil {
			t.Fatal(err)
		}
		if test.cookie != "" {
			request.Header.Set("Cookie", test.cookie)
		}

		got, ok := cookies.PasskeySignInToken(request)
		if got != test.want || ok != (test.want != "") {
			t.Errorf("PasskeySignInToken with %q = %q, %v; want %q", test.cookie, got, ok, test.want)
		}
	}
}

func TestCookies(t *testing.T) {
	tests := []struct {
		appURL        string
		wantSession   string
		wantRemoval   string
		wantWebAuthn  string
		wantEmailCode string
	}{
		{
			appURL:        "https://reviews.example.com",
			wantSession:   "__Host-session=abc; Path=/; Max-Age=2592000; HttpOnly; Secure; SameSite=Strict",
			wantRemoval:   "__Host-session=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Strict",
			wantWebAuthn:  "__Host-passkey=abc; Path=/; Max-Age=300; HttpOnly; Secure; SameSite=Strict",
			wantEmailCode: "__Host-email-code=abc; Path=/; Max-Age=600; HttpOnly; Secure; SameSite=Strict",
		},
		{
			appURL:        "http://localhost:8080",
			wantSession:   "session=abc; Path=/; Max-Age=2592000; HttpOnly; SameSite=Strict",
			wantRemoval:   "session=; Path=/; Max-Age=0; HttpOnly; SameSite=Strict",
			wantWebAuthn:  "passkey=abc; Path=/; Max-Age=300; HttpOnly; SameSite=Strict",
			wantEmailCode: "email-code=abc; Path=/; Max-Age=600; HttpOnly; SameSite=Strict",
		},
	}

	for _, test := range tests {
		t.Run(test.appURL, func(t *testing.T) {
			appURL, err := url.Parse(test.appURL)
			if err != nil {
				t.Fatal(err)
			}
			cookies := NewCookies(appURL)

			if got := cookies.Session("abc").String(); got != test.wantSession {
				t.Errorf("session cookie = %q, want %q", got, test.wantSession)
			}
			if got := cookies.Removal().String(); got != test.wantRemoval {
				t.Errorf("removal = %q, want %q", got, test.wantRemoval)
			}
			if got := cookies.PasskeySignIn("abc").String(); got != test.wantWebAuthn {
				t.Errorf("passkey cookie = %q, want %q", got, test.wantWebAuthn)
			}
			emailCode := cookies.EmailCode("abc")
			if got := emailCode.String(); got != test.wantEmailCode {
				t.Errorf("email-code cookie = %q, want %q", got, test.wantEmailCode)
			}

			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, test.appURL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := cookies.Token(request); ok {
				t.Error("Token found a token in a request without cookies")
			}
			request.Header.Set("Cookie", cookies.Name()+"=abc")
			if token, ok := cookies.Token(request); !ok || token != "abc" {
				t.Errorf("Token = %q, %v; want abc", token, ok)
			}
		})
	}
}

func TestNewSignInCode(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		code := NewSignInCode()
		if len(code) != SignInCodeLength || strings.Trim(code, "0123456789") != "" {
			t.Fatalf("NewSignInCode() = %q, want %d digits", code, SignInCodeLength)
		}
		seen[code] = true
	}
	// A thousand draws from a million codes repeat about once on average; more points at a broken source.
	if len(seen) < 990 {
		t.Errorf("1000 codes held only %d different ones", len(seen))
	}
}

func TestSignInCodeHMAC(t *testing.T) {
	secret := []byte(strings.Repeat("s", 32))
	id := uuid.NewV7()
	mac := SignInCodeHMAC(secret, id, "123456")

	if len(mac) != 32 || !bytes.Equal(mac, SignInCodeHMAC(secret, id, "123456")) {
		t.Fatalf("SignInCodeHMAC = %x, want 32 bytes, the same each time", mac)
	}
	for name, other := range map[string][]byte{
		"another code":    SignInCodeHMAC(secret, id, "123457"),
		"another request": SignInCodeHMAC(secret, uuid.NewV7(), "123456"),
		"another secret":  SignInCodeHMAC([]byte(strings.Repeat("t", 32)), id, "123456"),
	} {
		if bytes.Equal(mac, other) {
			t.Errorf("%s gives the same HMAC", name)
		}
	}
}
