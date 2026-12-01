package clientip

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestOf(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}

	tests := []struct {
		name      string
		trusted   []netip.Prefix
		remote    string
		forwarded []string
		want      string
	}{
		{name: "no proxy trusted: the connection", remote: "203.0.113.7:51000", forwarded: []string{"198.51.100.1"}, want: "203.0.113.7"},
		{name: "from an untrusted address the header is ignored", trusted: proxies, remote: "203.0.113.7:51000", forwarded: []string{"198.51.100.1"}, want: "203.0.113.7"},
		{name: "behind one trusted proxy", trusted: proxies, remote: "10.0.0.2:443", forwarded: []string{"198.51.100.1"}, want: "198.51.100.1"},
		{name: "a forged left-most address is skipped", trusted: proxies, remote: "10.0.0.2:443", forwarded: []string{"1.2.3.4, 198.51.100.1"}, want: "198.51.100.1"},
		{name: "two trusted proxies, two headers", trusted: proxies, remote: "10.0.0.3:443", forwarded: []string{"1.2.3.4, 198.51.100.1", "10.0.0.2"}, want: "198.51.100.1"},
		{name: "every hop trusted", trusted: proxies, remote: "10.0.0.3:443", forwarded: []string{"10.0.0.9"}, want: "10.0.0.9"},
		{name: "nonsense in the header stops the walk", trusted: proxies, remote: "10.0.0.2:443", forwarded: []string{"198.51.100.1, unknown"}, want: "10.0.0.2"},
		{name: "a trusted proxy without the header", trusted: proxies, remote: "10.0.0.2:443", want: "10.0.0.2"},
		{name: "IPv6 loopback proxy", trusted: proxies, remote: "[::1]:443", forwarded: []string{"2001:db8::7"}, want: "2001:db8::7"},
		{name: "IPv4 written as IPv6", remote: "[::ffff:203.0.113.7]:51000", want: "203.0.113.7"},
		{name: "an entry with a port", trusted: proxies, remote: "10.0.0.2:443", forwarded: []string{"198.51.100.1:51000"}, want: "198.51.100.1"},
		{name: "an IPv6 entry with a port", trusted: proxies, remote: "10.0.0.2:443", forwarded: []string{"[2001:db8::7]:51000"}, want: "2001:db8::7"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.RemoteAddr = test.remote
			for _, header := range test.forwarded {
				req.Header.Add("X-Forwarded-For", header)
			}

			if got := NewResolver(test.trusted, nil).Of(req); got.String() != test.want {
				t.Errorf("Of() = %s, want %s", got, test.want)
			}
		})
	}
}

func TestWarnsOnceAboutAnUnlistedProxy(t *testing.T) {
	var logs bytes.Buffer
	resolver := NewResolver(nil, slog.New(slog.NewTextHandler(&logs, nil)))

	request := func(forwarded string) {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.RemoteAddr = "172.21.0.1:51000"
		if forwarded != "" {
			req.Header.Set("X-Forwarded-For", forwarded)
		}
		resolver.Of(req)
	}

	request("")
	if logs.Len() != 0 {
		t.Errorf("a request without X-Forwarded-For logged %q", logs.String())
	}
	request("198.51.100.1")
	request("198.51.100.2")
	if got := strings.Count(logs.String(), "level=WARN"); got != 1 || !strings.Contains(logs.String(), "TRUSTED_PROXIES") {
		t.Errorf("%d warnings, want 1 about TRUSTED_PROXIES: %s", got, logs.String())
	}
}

func TestKey(t *testing.T) {
	tests := []struct{ addr, want string }{
		{addr: "203.0.113.7", want: "203.0.113.7"},
		{addr: "2001:db8:1:2:3:4:5:6", want: "2001:db8:1:2::/64"},
		{addr: "2001:db8:1:2:ffff::1", want: "2001:db8:1:2::/64"},
	}

	for _, test := range tests {
		if got := Key(netip.MustParseAddr(test.addr)); got != test.want {
			t.Errorf("Key(%s) = %s, want %s", test.addr, got, test.want)
		}
	}
}
