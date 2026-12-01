// Package config reads the app's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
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
	}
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
