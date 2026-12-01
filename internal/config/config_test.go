package config

import (
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestParseAppURL(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr string
	}{
		{raw: "https://reviews.example.com", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com/", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com:8443", want: "https://reviews.example.com:8443"},
		{raw: "http://localhost:8080", want: "http://localhost:8080"},
		{raw: "http://reviews.localhost", want: "http://reviews.localhost"},
		{raw: "https://Reviews.Example.COM", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com:443", want: "https://reviews.example.com"},
		{raw: "https://reviews.example.com:", want: "https://reviews.example.com"},
		{raw: "http://localhost:80", want: "http://localhost"},
		{raw: "https://reviews.example.com.", wantErr: "must not end its host name with a dot"},
		{raw: "http://LOCALHOST:8080", want: "http://localhost:8080"},
		{raw: "", wantErr: "not set"},
		{raw: "http://reviews.example.com", wantErr: "must use https"},
		{raw: "http://127.0.0.1:8080", wantErr: "not an IP address"},
		{raw: "http://[::1]:8080", wantErr: "not an IP address"},
		{raw: "https://192.168.1.10", wantErr: "not an IP address"},
		{raw: "localhost:8080", wantErr: "must start with https://"},
		{raw: "ftp://reviews.example.com", wantErr: "must start with https://"},
		{raw: "https://", wantErr: "must start with https://"},
		{raw: "https://reviews.example.com/app", wantErr: "under a path"},
		{raw: "https://reviews.example.com/?x=1", wantErr: "only a scheme and a host"},
		{raw: "https://admin@reviews.example.com", wantErr: "only a scheme and a host"},
	}

	for _, test := range tests {
		t.Run(test.raw, func(t *testing.T) {
			got, err := ParseAppURL(test.raw)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.String() != test.want {
				t.Errorf("ParseAppURL = %q, want %q", got, test.want)
			}
		})
	}
}

func TestSMTP(t *testing.T) {
	base := Config{SMTPHost: "smtp.example.com", SMTPFrom: "reviews@example.com"}
	with := func(change func(*Config)) Config {
		c := base
		change(&c)
		return c
	}

	tests := []struct {
		name    string
		config  Config
		want    SMTP
		wantOff bool
		wantErr string
	}{
		{name: "off without a host", config: Config{SMTPFrom: "reviews@example.com"}, wantOff: true},
		{name: "STARTTLS on 587 by default", config: base,
			want: SMTP{Host: "smtp.example.com", Port: 587, Security: SMTPStartTLS, From: "reviews@example.com", FromName: "Performance Reviews"}},
		{name: "TLS on 465", config: with(func(c *Config) { c.SMTPSecurity = "TLS" }),
			want: SMTP{Host: "smtp.example.com", Port: 465, Security: SMTPTLS, From: "reviews@example.com", FromName: "Performance Reviews"}},
		{name: "no encryption on a given port, with a sign-in and a name", config: with(func(c *Config) {
			c.SMTPSecurity, c.SMTPPort, c.SMTPUsername, c.SMTPPassword, c.SMTPFromName = "none", "1025", "user", "secret", "Reviews"
		}), want: SMTP{Host: "smtp.example.com", Port: 1025, Security: SMTPNone, Username: "user", Password: "secret", From: "reviews@example.com", FromName: "Reviews"}},
		{name: "unknown security", config: with(func(c *Config) { c.SMTPSecurity = "ssl" }), wantErr: "starttls, tls or none"},
		{name: "port out of range", config: with(func(c *Config) { c.SMTPPort = "70000" }), wantErr: "port number"},
		{name: "user name without a password", config: with(func(c *Config) { c.SMTPUsername = "user" }), wantErr: "both"},
		{name: "no sender", config: with(func(c *Config) { c.SMTPFrom = "" }), wantErr: "SMTP_FROM is not"},
		{name: "a name in the sender", config: with(func(c *Config) { c.SMTPFrom = "Reviews <reviews@example.com>" }), wantErr: "SMTP_FROM_NAME"},
		{name: "not an address", config: with(func(c *Config) { c.SMTPFrom = "reviews" }), wantErr: "email address alone"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok, err := test.config.SMTP()
			switch {
			case test.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Errorf("err = %v, want it to mention %q", err, test.wantErr)
				}
			case err != nil:
				t.Fatal(err)
			case ok == test.wantOff:
				t.Errorf("ok = %v, want %v", ok, !test.wantOff)
			case got != test.want:
				t.Errorf("SMTP() = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestParseAppSecret(t *testing.T) {
	tests := []struct {
		raw     string
		wantErr string
	}{
		{raw: "", wantErr: "not set"},
		{raw: strings.Repeat("a", 31), wantErr: "at least 32"},
		{raw: strings.Repeat("a", 32)},
		{raw: strings.Repeat("0f", 32)},
	}

	for _, test := range tests {
		key, err := ParseAppSecret(test.raw)
		if test.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Errorf("ParseAppSecret(%d characters) err = %v, want it to mention %q", len(test.raw), err, test.wantErr)
			}
			continue
		}
		if err != nil || string(key) != test.raw {
			t.Errorf("ParseAppSecret(%d characters) = %q, %v", len(test.raw), key, err)
		}
	}
}

func TestParseTrustedProxies(t *testing.T) {
	tests := []struct {
		raw     string
		want    []string
		wantErr string
	}{
		{raw: "", want: nil},
		{raw: "127.0.0.1", want: []string{"127.0.0.1/32"}},
		{raw: "10.1.2.3/8, ::1 fd00::/8", want: []string{"10.0.0.0/8", "::1/128", "fd00::/8"}},
		{raw: "::ffff:192.0.2.1", want: []string{"192.0.2.1/32"}},
		{raw: "proxy.example.com", wantErr: "not an IP address"},
	}

	for _, test := range tests {
		got, err := ParseTrustedProxies(test.raw)
		if test.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Errorf("ParseTrustedProxies(%q) err = %v, want it to mention %q", test.raw, err, test.wantErr)
			}
			continue
		}
		var gotText []string
		for _, prefix := range got {
			gotText = append(gotText, prefix.String())
		}
		if err != nil || !slices.Equal(gotText, test.want) {
			t.Errorf("ParseTrustedProxies(%q) = %q, %v; want %q", test.raw, gotText, err, test.want)
		}
	}
}

func TestOIDC(t *testing.T) {
	const tenant = "72f988bf-86f1-41af-91ab-2d7cd011db47"
	https, err := ParseAppURL("https://reviews.example.com")
	if err != nil {
		t.Fatal(err)
	}
	localhost, err := ParseAppURL("http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	client := func(c Config) Config {
		c.OIDCClientID, c.OIDCClientSecret = "app", "secret"
		return c
	}

	tests := []struct {
		name    string
		config  Config
		appURL  *url.URL
		want    OIDC
		off     bool
		wantErr string
	}{
		{name: "off", off: true},
		{name: "a client ID without an issuer", config: Config{OIDCClientID: "app"}, wantErr: "OIDC_CLIENT_ID is set, but OIDC_ISSUER is not"},
		{name: "a domain without an issuer", config: Config{OIDCGoogleDomain: "example.com"}, wantErr: "OIDC_GOOGLE_DOMAIN is set, but OIDC_ISSUER is not"},
		{
			name:   "Google with its domain",
			config: client(Config{OIDCIssuer: "https://accounts.google.com", OIDCGoogleDomain: " Example.COM "}),
			want:   OIDC{Issuer: "https://accounts.google.com", ClientID: "app", ClientSecret: "secret", Name: "Google", Kind: OIDCGoogle, GoogleDomain: "example.com"},
		},
		{name: "Google without a domain", config: client(Config{OIDCIssuer: "https://accounts.google.com"}), wantErr: "OIDC_GOOGLE_DOMAIN must be"},
		{name: "Google with an address for a domain", config: client(Config{OIDCIssuer: "https://accounts.google.com", OIDCGoogleDomain: "ana@example.com"}), wantErr: "OIDC_GOOGLE_DOMAIN must be"},
		{
			name:   "Entra with a tenant",
			config: client(Config{OIDCIssuer: "https://login.microsoftonline.com/" + strings.ToUpper(tenant) + "/v2.0"}),
			want:   OIDC{Issuer: "https://login.microsoftonline.com/" + strings.ToUpper(tenant) + "/v2.0", ClientID: "app", ClientSecret: "secret", Name: "Microsoft", Kind: OIDCEntra, EntraTenant: tenant},
		},
		{name: "Entra for every tenant", config: client(Config{OIDCIssuer: "https://login.microsoftonline.com/common/v2.0"}), wantErr: "not common, organizations or consumers"},
		{name: "Entra for every organization", config: client(Config{OIDCIssuer: "https://login.microsoftonline.com/organizations/v2.0"}), wantErr: "<tenant ID>"},
		{name: "Entra by domain name", config: client(Config{OIDCIssuer: "https://login.microsoftonline.com/contoso.onmicrosoft.com/v2.0"}), wantErr: "<tenant ID>"},
		{name: "Entra's version 1 issuer", config: client(Config{OIDCIssuer: "https://login.microsoftonline.com/" + tenant + "/"}), wantErr: "<tenant ID>"},
		{
			name:   "Keycloak with a name",
			config: client(Config{OIDCIssuer: "https://sso.example.com/realms/acme", OIDCName: " Acme SSO "}),
			want:   OIDC{Issuer: "https://sso.example.com/realms/acme", ClientID: "app", ClientSecret: "secret", Name: "Acme SSO", Kind: OIDCGeneric},
		},
		{
			name:   "another provider without a name",
			config: client(Config{OIDCIssuer: "https://example.okta.com"}),
			want:   OIDC{Issuer: "https://example.okta.com", ClientID: "app", ClientSecret: "secret", Name: "SSO", Kind: OIDCGeneric},
		},
		{name: "a name too long", config: client(Config{OIDCIssuer: "https://example.okta.com", OIDCName: strings.Repeat("x", 41)}), wantErr: "OIDC_NAME must be 1 to 40"},
		{name: "a name with a control character", config: client(Config{OIDCIssuer: "https://example.okta.com", OIDCName: "Ok\x07ta"}), wantErr: "OIDC_NAME must be"},
		{name: "a name that turns text around", config: client(Config{OIDCIssuer: "https://example.okta.com", OIDCName: "Ok\u202eta"}), wantErr: "OIDC_NAME must be"},
		{name: "a domain for another provider", config: client(Config{OIDCIssuer: "https://example.okta.com", OIDCGoogleDomain: "example.com"}), wantErr: "not Google's issuer"},
		{name: "no client secret", config: Config{OIDCIssuer: "https://example.okta.com", OIDCClientID: "app"}, wantErr: "set OIDC_CLIENT_ID and OIDC_CLIENT_SECRET"},
		{name: "plain http", config: client(Config{OIDCIssuer: "http://sso.example.com/realms/acme"}), wantErr: "must use https"},
		{
			name:   "plain http while the app runs on localhost",
			config: client(Config{OIDCIssuer: "http://dex:5556/dex"}),
			appURL: localhost,
			want:   OIDC{Issuer: "http://dex:5556/dex", ClientID: "app", ClientSecret: "secret", Name: "SSO", Kind: OIDCGeneric},
		},
		{name: "not a URL", config: client(Config{OIDCIssuer: "accounts.google.com"}), wantErr: "must be the identity provider's issuer URL"},
		{name: "a query", config: client(Config{OIDCIssuer: "https://sso.example.com/?realm=acme"}), wantErr: "no user, query or fragment"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			appURL := test.appURL
			if appURL == nil {
				appURL = https
			}

			got, ok, err := test.config.OIDC(appURL)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if ok == test.off || got != test.want {
				t.Errorf("OIDC() = %+v, %v; want %+v, %v", got, ok, test.want, !test.off)
			}
		})
	}
}

func TestRefuseExampleSettings(t *testing.T) {
	served, err := ParseAppURL("https://reviews.example.com")
	if err != nil {
		t.Fatal(err)
	}
	local, err := ParseAppURL("http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // G101: made-up settings for the test.
	own := Config{
		AppSecret:        strings.Repeat("a", 64),
		DatabaseURL:      "postgres://app_api:9f2c4b@db:5432/app",
		DatabaseOwnerURL: "postgres://app_owner:7e1d0a@db:5432/app",
		SMTPHost:         "smtp.example.com",
	}

	tests := []struct {
		name    string
		appURL  *url.URL
		change  func(*Config)
		wantErr string
	}{
		{name: "your own settings", appURL: served},
		{name: "the example secret", appURL: served, change: func(c *Config) { c.AppSecret = exampleAppSecret }, wantErr: "APP_SECRET is the example"},
		{name: "an example request password", appURL: served, change: func(c *Config) { c.DatabaseURL = "postgres://app_api:dev-api-password@db:5432/app" }, wantErr: "DATABASE_URL uses a password from .env.example"},
		{name: "an example owner password", appURL: served, change: func(c *Config) { c.DatabaseOwnerURL = "postgres://app_owner:dev-owner-password@db:5432/app" }, wantErr: "DATABASE_OWNER_URL"},
		{name: "Mailpit", appURL: served, change: func(c *Config) { c.SMTPHost = "mailpit" }, wantErr: "SMTP_HOST is mailpit"},
		{name: "all the examples on localhost", appURL: local, change: func(c *Config) {
			c.AppSecret, c.DatabaseURL, c.SMTPHost = exampleAppSecret, "postgres://app_api:dev-api-password@localhost:55432/app", "mailpit"
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := own
			if test.change != nil {
				test.change(&c)
			}

			err := RefuseExampleSettings(test.appURL, c)
			if test.wantErr == "" && err != nil {
				t.Fatalf("err = %v, want none", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("err = %v, want one containing %q", err, test.wantErr)
			}
		})
	}
}

// The check knows .env.example's APP_SECRET.
func TestExampleAppSecretIsTheExamples(t *testing.T) {
	example, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(example), "\nAPP_SECRET="+exampleAppSecret+"\n") {
		t.Errorf(".env.example's APP_SECRET is not %q; update exampleAppSecret with it", exampleAppSecret)
	}
}
