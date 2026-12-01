// Package config reads the app's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
)

// Config holds the settings every command needs.
type Config struct {
	ListenAddr string
	// AppURL is the address people open the app at; see ParseAppURL.
	AppURL string
	// DatabaseURL connects as the app_api role, which serves requests.
	DatabaseURL string
	// DatabaseAuthURL connects as the app_auth role, which starts the session of a verified passkey sign-in.
	DatabaseAuthURL string
	// DatabaseWorkerURL connects as the app_worker role, which runs background jobs.
	DatabaseWorkerURL string
	// DatabaseOwnerURL connects as the app_owner role, which owns the tables and runs migrations.
	DatabaseOwnerURL string

	// SMTP settings; see SMTP.
	SMTPHost, SMTPPort, SMTPSecurity, SMTPUsername, SMTPPassword, SMTPFrom, SMTPFromName string
	// AppSecret keys the HMACs that stand for sign-in codes in the database; see ParseAppSecret.
	AppSecret string
	// TrustedProxies lists the reverse proxies whose X-Forwarded-For the app believes; see ParseTrustedProxies.
	TrustedProxies string
}

// Load reads the configuration from the environment, filling in defaults.
func Load() Config {
	return Config{
		ListenAddr:        getenv("APP_LISTEN_ADDR", ":8080"),
		AppURL:            os.Getenv("APP_URL"),
		DatabaseURL:       os.Getenv("DATABASE_URL"),
		DatabaseAuthURL:   os.Getenv("DATABASE_AUTH_URL"),
		DatabaseWorkerURL: os.Getenv("DATABASE_WORKER_URL"),
		DatabaseOwnerURL:  os.Getenv("DATABASE_OWNER_URL"),
		SMTPHost:          os.Getenv("SMTP_HOST"),
		SMTPPort:          os.Getenv("SMTP_PORT"),
		SMTPSecurity:      os.Getenv("SMTP_SECURITY"),
		SMTPUsername:      os.Getenv("SMTP_USERNAME"),
		SMTPPassword:      os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:          os.Getenv("SMTP_FROM"),
		SMTPFromName:      os.Getenv("SMTP_FROM_NAME"),
		AppSecret:         os.Getenv("APP_SECRET"),
		TrustedProxies:    os.Getenv("TRUSTED_PROXIES"),
	}
}

// SMTPSecurity says how the connection to the mail server is encrypted.
type SMTPSecurity string

// The ways to reach the mail server. There is no opportunistic mode: a server that stopped offering STARTTLS
// would silently get the mail in plain text.
const (
	// SMTPStartTLS connects in plain text and requires STARTTLS before anything is sent, usually on port 587.
	SMTPStartTLS SMTPSecurity = "starttls"
	// SMTPTLS connects with TLS from the start, usually on port 465.
	SMTPTLS SMTPSecurity = "tls"
	// SMTPNone never encrypts, for a mail server on the same machine or network, such as Mailpit.
	SMTPNone SMTPSecurity = "none"
)

var smtpPorts = map[SMTPSecurity]int{SMTPStartTLS: 587, SMTPTLS: 465, SMTPNone: 25}

// SMTP is how the app sends email.
type SMTP struct {
	Host     string
	Port     int
	Security SMTPSecurity
	// Username and Password sign in to the server; both are empty when it needs no sign-in.
	Username string
	Password string
	// From is the sender's address, and FromName the name shown with it.
	From     string
	FromName string
}

// SMTP returns the settings for sending email from SMTP_HOST, SMTP_PORT, SMTP_SECURITY (starttls, the default,
// tls or none), SMTP_USERNAME, SMTP_PASSWORD, SMTP_FROM and SMTP_FROM_NAME. ok is false when SMTP_HOST is not
// set: the app then sends no email, so it offers no sign-in codes. Settings that do not fit together are an
// error, so a typo stops the app instead of switching email off.
func (c Config) SMTP() (smtp SMTP, ok bool, err error) {
	if c.SMTPHost == "" {
		return SMTP{}, false, nil
	}

	smtp = SMTP{
		Host:     c.SMTPHost,
		Security: SMTPSecurity(strings.ToLower(c.SMTPSecurity)),
		Username: c.SMTPUsername,
		Password: c.SMTPPassword,
		FromName: c.SMTPFromName,
	}
	if smtp.Security == "" {
		smtp.Security = SMTPStartTLS
	}
	defaultPort, known := smtpPorts[smtp.Security]
	if !known {
		return SMTP{}, false, fmt.Errorf("SMTP_SECURITY %q must be starttls, tls or none", c.SMTPSecurity)
	}

	smtp.Port = defaultPort
	if c.SMTPPort != "" {
		port, err := strconv.Atoi(c.SMTPPort)
		if err != nil || port < 1 || port > 65535 {
			return SMTP{}, false, fmt.Errorf("SMTP_PORT %q must be a port number", c.SMTPPort)
		}
		smtp.Port = port
	}

	if (smtp.Username == "") != (smtp.Password == "") {
		return SMTP{}, false, errors.New("set both SMTP_USERNAME and SMTP_PASSWORD, or neither")
	}

	if c.SMTPFrom == "" {
		return SMTP{}, false, errors.New("SMTP_HOST is set, but SMTP_FROM is not; set it to the address the app sends email from")
	}
	from, err := mail.ParseAddress(c.SMTPFrom)
	if err != nil || from.Name != "" {
		return SMTP{}, false, fmt.Errorf("SMTP_FROM %q must be an email address alone, such as reviews@example.com; set the name in SMTP_FROM_NAME", c.SMTPFrom)
	}
	smtp.From = from.Address
	if smtp.FromName == "" {
		smtp.FromName = "Performance Reviews"
	}

	return smtp, true, nil
}

// minSecretLength is the shortest APP_SECRET accepted: 32 bytes, as `openssl rand -hex 32` makes 64.
const minSecretLength = 32

// ParseAppSecret checks APP_SECRET, the key of the HMACs that stand for sign-in codes in the database, so that
// someone who can read the database but not the app's settings cannot work out a code. Changing it only makes
// the codes sent before invalid.
func ParseAppSecret(raw string) ([]byte, error) {
	switch {
	case raw == "":
		return nil, errors.New("APP_SECRET is not set; email sign-in needs it. Generate one with: openssl rand -hex 32")
	case len(raw) < minSecretLength:
		return nil, fmt.Errorf("APP_SECRET is %d characters long; it needs at least %d. Generate one with: openssl rand -hex 32", len(raw), minSecretLength)
	}

	return []byte(raw), nil
}

// ParseTrustedProxies reads TRUSTED_PROXIES: the addresses, or networks in CIDR notation, of the reverse proxies
// in front of the app, separated by commas or spaces, such as "127.0.0.1, 172.16.0.0/12". The app takes a
// request's client address from X-Forwarded-For only when the request comes from one of them. Empty, the
// default, trusts none and uses the address the connection comes from.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for field := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if prefix, err := netip.ParsePrefix(field); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}

		addr, err := netip.ParseAddr(field)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXIES: %q is not an IP address or a network such as 10.0.0.0/8", field)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}

	return prefixes, nil
}

// ParseAppURL checks APP_URL, the address people open the app at, such as https://reviews.example.com. Sign-in
// links start with it, and the session cookie needs HTTPS, so plain http is accepted only for localhost, for
// trying the app out and for development. Passkeys belong to its host name, which must be a domain name:
// browsers refuse passkeys for an IP address. It is returned as browsers write an origin: the host name in
// lower case, without the scheme's default port, so it matches what they send.
func ParseAppURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("APP_URL is not set; set it to the address people open the app at, such as https://reviews.example.com")
	}

	appURL, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("APP_URL: %w", err)
	}

	switch {
	case appURL.Scheme != "https" && appURL.Scheme != "http", appURL.Host == "":
		return nil, fmt.Errorf("APP_URL %q must start with https:// and a host name", raw)
	case appURL.User != nil, appURL.Path != "" && appURL.Path != "/", appURL.RawQuery != "", appURL.Fragment != "":
		return nil, fmt.Errorf("APP_URL %q must be only a scheme and a host, such as https://reviews.example.com; the app cannot be served under a path", raw)
	case strings.HasSuffix(appURL.Hostname(), "."):
		return nil, fmt.Errorf("APP_URL %q must not end its host name with a dot", raw)
	case isIPAddress(appURL.Hostname()):
		return nil, fmt.Errorf("APP_URL %q must use a host name, such as localhost, not an IP address: browsers allow passkeys only for host names", raw)
	case appURL.Scheme == "http" && !isLocalhost(appURL.Hostname()):
		return nil, fmt.Errorf("APP_URL %q must use https; plain http works only for localhost", raw)
	}

	host, port := strings.ToLower(appURL.Hostname()), appURL.Port()
	if port == "" || port == defaultPorts[appURL.Scheme] {
		appURL.Host = host
	} else {
		appURL.Host = net.JoinHostPort(host, port)
	}
	appURL.Path = ""
	return appURL, nil
}

var defaultPorts = map[string]string{"http": "80", "https": "443"}

func isLocalhost(host string) bool {
	host = strings.ToLower(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

func isIPAddress(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}

	return fallback
}
