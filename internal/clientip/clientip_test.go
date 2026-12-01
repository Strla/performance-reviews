package clientip

import (
	"net/http/httptest"
	"net/netip"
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
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.RemoteAddr = test.remote
			for _, header := range test.forwarded {
				req.Header.Add("X-Forwarded-For", header)
			}

			if got := NewResolver(test.trusted).Of(req); got.String() != test.want {
				t.Errorf("Of() = %s, want %s", got, test.want)
			}
		})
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
