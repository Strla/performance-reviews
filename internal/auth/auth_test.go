package auth

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"
	"testing"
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

func TestCookies(t *testing.T) {
	tests := []struct {
		appURL      string
		wantSession string
		wantRemoval string
	}{
		{
			appURL:      "https://reviews.example.com",
			wantSession: "__Host-session=abc; Path=/; Max-Age=2592000; HttpOnly; Secure; SameSite=Strict",
			wantRemoval: "__Host-session=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Strict",
		},
		{
			appURL:      "http://localhost:8080",
			wantSession: "session=abc; Path=/; Max-Age=2592000; HttpOnly; SameSite=Strict",
			wantRemoval: "session=; Path=/; Max-Age=0; HttpOnly; SameSite=Strict",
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
