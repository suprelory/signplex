package siteicon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"signplex/internal/outbound"
)

type iconTransport struct {
	site             *url.URL
	origin, external http.RoundTripper
}

func iconTransports(site *url.URL, route outbound.Route) (iconTransport, func()) {
	t := iconTransport{site: site, origin: http.DefaultTransport, external: publicTransport}
	if route.Transport == nil {
		return t, func() {}
	}
	external := publicTransport.Clone()
	external.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return outbound.DialResolved(ctx, network, address, func(ip net.IP) bool {
			addr, ok := netip.AddrFromSlice(ip)
			return ok && publicIP(addr)
		}, route.DialPinned)
	}
	t.origin, t.external = route.Transport, external
	return t, external.CloseIdleConnections
}

func (t iconTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	if u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || (t.site.Scheme == "https" && u.Scheme != "https") {
		return nil, errors.New("unsupported icon URL")
	}
	if u.Scheme == t.site.Scheme && strings.EqualFold(u.Hostname(), t.site.Hostname()) && port(u) == port(t.site) {
		// The administrator may explicitly configure an internal site.
		return t.origin.RoundTrip(req)
	}
	return t.external.RoundTrip(req)
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}
var globalIPv6 = netip.MustParsePrefix("2000::/3")

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, network := range nonPublic {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

// Check the actual socket destination, including after DNS resolution and redirects.
// A site can advertise a CDN logo without gaining access to other internal hosts.
var publicTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	d := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	d.Control = func(_, address string, _ syscall.RawConn) error {
		peer, err := netip.ParseAddrPort(address)
		if err != nil || !publicIP(peer.Addr()) {
			return errors.New("external icon requires a public address")
		}
		return nil
	}
	t.DialContext = d.DialContext
	return t
}()
