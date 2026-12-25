package httpclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrSSRFBlocked reports an outbound URL or resolved IP rejected by SSRF rules.
	ErrSSRFBlocked = errors.New("HTTPCLIENT_SSRF_BLOCKED")
	// ErrRedirectBlocked reports an outbound HTTP redirect blocked by policy.
	ErrRedirectBlocked = errors.New("HTTPCLIENT_REDIRECT_BLOCKED")
)

var blockedIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking (RFC 2544)
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved / Class E
	netip.MustParsePrefix("255.255.255.255/32"), // Limited broadcast
	netip.MustParsePrefix("64:ff9b::/96"),       // NAT64 well-known (RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"),     // NAT64 local-use (RFC 8215)
	netip.MustParsePrefix("100::/64"),           // Discard-only (RFC 6666)
	netip.MustParsePrefix("2001::/32"),          // Teredo (RFC 4380)
	netip.MustParsePrefix("2002::/16"),          // 6to4 (RFC 3056)
	netip.MustParsePrefix("::/96"),              // IPv4-compatible IPv6
	netip.MustParsePrefix("fec0::/10"),          // Deprecated site-local IPv6
}

// IsBlockedIP mirrors modules/mcp.IsBlockedIP: blocks loopback, RFC1918, ULA,
// link-local/cloud metadata, CGNAT, NAT64, tunneling, multicast, and reserved IPs.
func IsBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || !ip.IsGlobalUnicast() {
		return true
	}
	for _, pfx := range blockedIPPrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateTargetURL checks scheme, userinfo, and literal host/IP restrictions.
func ValidateTargetURL(rawURL string, allowHTTP, allowPrivate bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: invalid target URL", ErrSSRFBlocked)
	}
	if u.User != nil {
		return fmt.Errorf("%w: URL userinfo forbidden", ErrSSRFBlocked)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !allowHTTP {
			return fmt.Errorf("%w: https required", ErrSSRFBlocked)
		}
	default:
		return fmt.Errorf("%w: unsupported scheme %q", ErrSSRFBlocked, u.Scheme)
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return fmt.Errorf("%w: empty hostname", ErrSSRFBlocked)
	}
	if strings.ContainsRune(host, '%') {
		return fmt.Errorf("%w: IPv6 zone identifier blocked", ErrSSRFBlocked)
	}
	if !allowPrivate {
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
			return fmt.Errorf("%w: internal hostname %q blocked", ErrSSRFBlocked, host)
		}
		if ip, err := netip.ParseAddr(host); err == nil && IsBlockedIP(ip) {
			return fmt.Errorf("%w: private/local IP %s blocked", ErrSSRFBlocked, ip)
		}
	}
	return nil
}

func newSSRFDialContext(timeout time.Duration, allowPrivate bool, lookup func(context.Context, string) ([]netip.Addr, error)) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout}
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		var ips []netip.Addr
		if parsed, parseErr := netip.ParseAddr(host); parseErr == nil {
			ips = []netip.Addr{parsed}
		} else {
			ips, err = lookup(ctx, host)
			if err != nil {
				return nil, err
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: host %q resolved to no addresses", ErrSSRFBlocked, host)
		}
		for _, ip := range ips {
			if !allowPrivate && IsBlockedIP(ip) {
				return nil, fmt.Errorf("%w: resolved IP %s blocked", ErrSSRFBlocked, ip)
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dErr == nil {
				return conn, nil
			}
			lastErr = dErr
		}
		return nil, lastErr
	}
}
