package config

import (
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
