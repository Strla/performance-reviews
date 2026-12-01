// Package clientip works out the address a request comes from, behind the reverse proxies the app trusts, for
// limits per client.
package clientip

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
)

// Resolver finds a request's client address.
type Resolver struct {
	trusted []netip.Prefix
	logger  *slog.Logger
	warned  *sync.Once
}

// NewResolver returns a Resolver that believes X-Forwarded-For only on requests from trusted, the reverse
// proxies in front of the app. The first time a request carries X-Forwarded-For from an address that is not
// trusted, it logs a warning to logger: behind a proxy that TRUSTED_PROXIES does not list, every client counts
// as the proxy, and all of them share one limit.
func NewResolver(trusted []netip.Prefix, logger *slog.Logger) Resolver {
	return Resolver{trusted: trusted, logger: logger, warned: new(sync.Once)}
}

// Of returns the client address of r. A client can write anything into X-Forwarded-For, but each proxy appends
// the address its connection came from, so the right-most address that is not a trusted proxy is the client:
// the left-most could be forged ("The perils of the 'real' client IP", Adam Pritchard). Without a trusted proxy
// in front, it is the address of the connection. It is the zero Addr only if RemoteAddr cannot be read.
func (r Resolver) Of(req *http.Request) netip.Addr {
	addr := remoteAddr(req)
	if !r.isTrusted(addr) {
		if r.logger != nil && req.Header.Get("X-Forwarded-For") != "" {
			r.warned.Do(func() {
				r.logger.Warn("a request came through a proxy that TRUSTED_PROXIES does not list, so its clients share one limit; "+
					"if the app runs behind a reverse proxy, set TRUSTED_PROXIES to it", "remote_addr", addr.String())
			})
		}
		return addr
	}

	// Every X-Forwarded-For header counts, as one list in order.
	var hops []string
	for _, header := range req.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(header, ",")...)
	}
	for _, hop := range slices.Backward(hops) {
		hop, err := parseHop(strings.TrimSpace(hop))
		if err != nil {
			// Something before this proxy wrote nonsense; what is left of the list cannot be trusted.
			return addr
		}
		hop = hop.Unmap()
		if !r.isTrusted(hop) {
			return hop
		}
		addr = hop
	}

	// Every hop is a trusted proxy: the request started at the first of them.
	return addr
}

// parseHop reads one X-Forwarded-For entry: an address, or an address with a port, as some proxies write it
// ("203.0.113.7:51000", "[2001:db8::1]:51000").
func parseHop(hop string) (netip.Addr, error) {
	if addrPort, err := netip.ParseAddrPort(hop); err == nil {
		return addrPort.Addr(), nil
	}

	return netip.ParseAddr(hop)
}

func (r Resolver) isTrusted(addr netip.Addr) bool {
	for _, prefix := range r.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}

	return false
}

func remoteAddr(req *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		host = req.RemoteAddr
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}

	return addr.Unmap()
}

// Key returns the name a client address is counted under: the address itself for IPv4, and its /64 network for
// IPv6, since one client usually holds a whole /64 and can pick any address in it.
func Key(addr netip.Addr) string {
	if addr.Is6() {
		prefix, err := addr.Prefix(64)
		if err == nil {
			return prefix.String()
		}
	}

	return addr.String()
}

type addrKey struct{}

// With returns a context that carries a request's client address.
func With(ctx context.Context, addr netip.Addr) context.Context {
	return context.WithValue(ctx, addrKey{}, addr)
}

// From returns the client address in ctx; the zero Addr if there is none.
func From(ctx context.Context) netip.Addr {
	addr, _ := ctx.Value(addrKey{}).(netip.Addr)
	return addr
}
