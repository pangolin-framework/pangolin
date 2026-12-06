package http

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

// ErrInvalidProxyConfig indicates an invalid CIDR or IP entry in TrustedProxies.
var ErrInvalidProxyConfig = errors.New("HTTP_INVALID_PROXY_CONFIG")

// ClientInfo carries the untamperable client network identity resolved from an
// incoming HTTP request against configured trusted proxy CIDRs.
type ClientInfo struct {
	// IP is the resolved client IP (IPv4-mapped IPv6 addresses are unmapped).
	IP netip.Addr
	// DirectIP is the immediate TCP peer IP from r.RemoteAddr.
	DirectIP netip.Addr
	// Trusted is true if and only if DirectIP matched a configured trusted proxy
	// CIDR and a valid forwarded client IP was extracted without malformed hops.
	Trusted bool
	// Scheme is "https" or "http". Forwarded proto is honored only when DirectIP
	// is a trusted proxy.
	Scheme string
	// Host is the effective host. Forwarded host is honored only when DirectIP
	// is a trusted proxy.
	Host string
}

var clientInfoVar = ambient.New[ClientInfo]()

// ClientFromContext reads the ClientInfo installed by ClientMiddleware.
func ClientFromContext(ctx context.Context) (ClientInfo, bool) {
	return clientInfoVar.Current(ctx)
}

// ClientResolver parses trusted reverse-proxy headers fail-closed.
// Forwarded headers are completely ignored unless RemoteAddr belongs to one of
// the configured trusted proxy CIDRs, preventing client IP/scheme spoofing.
type ClientResolver struct {
	trusted       []netip.Prefix
	trustXRealIP  bool
	trustFwdProto bool
	trustFwdHost  bool
}

// ClientResolverOption customizes ClientResolver behavior.
type ClientResolverOption func(*ClientResolver)

// WithTrustXRealIP controls whether X-Real-IP is consulted when X-Forwarded-For
// is absent behind a trusted proxy (default true).
func WithTrustXRealIP(enabled bool) ClientResolverOption {
	return func(r *ClientResolver) { r.trustXRealIP = enabled }
}

// WithTrustForwardedProto controls whether X-Forwarded-Proto is honored from a
// trusted proxy (default true).
func WithTrustForwardedProto(enabled bool) ClientResolverOption {
	return func(r *ClientResolver) { r.trustFwdProto = enabled }
}

// WithTrustForwardedHost controls whether X-Forwarded-Host is honored from a
// trusted proxy (default false for safety unless explicitly enabled).
func WithTrustForwardedHost(enabled bool) ClientResolverOption {
	return func(r *ClientResolver) { r.trustFwdHost = enabled }
}

// NewClientResolver parses trustedCIDRs (accepting both CIDRs like "10.0.0.0/8"
// and single IPs like "127.0.0.1" or "::1") and returns an immutable resolver.
func NewClientResolver(trustedCIDRs []string, opts ...ClientResolverOption) (*ClientResolver, error) {
	prefixes := make([]netip.Prefix, 0, len(trustedCIDRs))
	for _, raw := range trustedCIDRs {
		s := strings.TrimSpace(raw)
		if s == "" {
			return nil, fmt.Errorf("%w: empty CIDR entry", ErrInvalidProxyConfig)
		}
		if strings.Contains(s, "/") {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid CIDR %q: %v", ErrInvalidProxyConfig, raw, err)
			}
			p = p.Masked()
			if p.Addr().Is4In6() && p.Bits() >= 96 {
				p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked()
			}
			prefixes = append(prefixes, p)
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil || addr.Zone() != "" {
			return nil, fmt.Errorf("%w: invalid IP %q: %v", ErrInvalidProxyConfig, raw, err)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	r := &ClientResolver{
		trusted:       prefixes,
		trustXRealIP:  true,
		trustFwdProto: true,
		trustFwdHost:  false,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r, nil
}

// IsTrusted reports whether addr falls inside any configured trusted proxy CIDR.
func (cr *ClientResolver) IsTrusted(addr netip.Addr) bool {
	if cr == nil || !addr.IsValid() {
		return false
	}
	addr = addr.WithZone("").Unmap()
	for _, p := range cr.trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Resolve computes the untamperable ClientInfo for req.
// X-Forwarded-For is walked right-to-left, peeling only hops in TrustedProxies
// and stopping at the first untrusted hop.
func (cr *ClientResolver) Resolve(req *http.Request) ClientInfo {
	if req == nil {
		return ClientInfo{Scheme: "http"}
	}
	direct := parseRemoteAddr(req.RemoteAddr)
	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}
	info := ClientInfo{
		IP:       direct,
		DirectIP: direct,
		Trusted:  false,
		Scheme:   scheme,
		Host:     req.Host,
	}
	if !cr.IsTrusted(direct) {
		return info
	}

	// Resolve and validate forwarded client IP BEFORE applying forwarded
	// Scheme/Host so malformed or conflicting proxy chains fail closed cleanly
	// without honoring spoofed X-Forwarded-Proto or X-Forwarded-Host headers.
	xffValues := req.Header.Values("X-Forwarded-For")
	if len(xffValues) > 0 {
		var hops []string
		for _, line := range xffValues {
			for _, part := range strings.Split(line, ",") {
				trimmed := strings.TrimSpace(part)
				if trimmed == "" {
					// Empty/comma-only XFF or empty segment between commas fails closed;
					// do not fall back to X-Real-IP and do not honor forwarded Scheme/Host.
					return info
				}
				hops = append(hops, trimmed)
			}
		}
		var leftmostValid netip.Addr
		foundClient := false
		for i := len(hops) - 1; i >= 0; i-- {
			addr, err := parseIPToken(hops[i])
			if err != nil {
				// Malformed hop in XFF chain fails closed to DirectIP, Trusted=false.
				return info
			}
			leftmostValid = addr
			if !cr.IsTrusted(addr) {
				info.IP = addr
				info.Trusted = true
				foundClient = true
				break
			}
		}
		if !foundClient {
			// Every hop in XFF was a trusted proxy; use the leftmost valid hop.
			if !leftmostValid.IsValid() {
				return info
			}
			info.IP = leftmostValid
			info.Trusted = true
		}
	} else if cr.trustXRealIP {
		xRealValues := req.Header.Values("X-Real-IP")
		if len(xRealValues) > 0 {
			var resolved netip.Addr
			for _, raw := range xRealValues {
				addr, err := parseIPToken(raw)
				if err != nil {
					return info
				}
				if resolved.IsValid() && resolved != addr {
					// Conflicting X-Real-IP header lines fail closed.
					return info
				}
				resolved = addr
			}
			if resolved.IsValid() {
				info.IP = resolved
				info.Trusted = true
			}
		}
	}

	if cr.trustFwdProto {
		if proto, ok := resolveForwardedProto(req.Header.Values("X-Forwarded-Proto")); ok {
			info.Scheme = proto
		}
	}
	if cr.trustFwdHost {
		if h, ok := resolveForwardedHost(req.Header.Values("X-Forwarded-Host")); ok {
			info.Host = h
		}
	}

	return info
}

// ClientMiddleware resolves ClientInfo for every request and binds it into the
// request context via a package-private ambient.Var.
func ClientMiddleware(resolver *ClientResolver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if isNilInterface(next) {
			return http.NotFoundHandler()
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			info := resolver.Resolve(r)
			ctx := clientInfoVar.With(r.Context(), info)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func parseRemoteAddr(remoteAddr string) netip.Addr {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return netip.Addr{}
	}
	host := trimmed
	if h, _, err := net.SplitHostPort(trimmed); err == nil {
		host = h
	} else if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		host = trimmed[1 : len(trimmed)-1]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return addr.WithZone("").Unmap()
}

func parseIPToken(raw string) (netip.Addr, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return netip.Addr{}, errors.New("empty IP token")
	}
	bracketed := false
	if strings.HasPrefix(trimmed, "[") {
		bracketed = true
		if strings.HasSuffix(trimmed, "]") {
			inner := trimmed[1 : len(trimmed)-1]
			if strings.ContainsAny(inner, "[]") {
				return netip.Addr{}, errors.New("unbalanced brackets")
			}
			trimmed = inner
		} else {
			host, port, err := net.SplitHostPort(trimmed)
			if err != nil {
				return netip.Addr{}, err
			}
			if !isValidPort(port) {
				return netip.Addr{}, errors.New("invalid port")
			}
			trimmed = host
		}
	} else if strings.ContainsAny(trimmed, "[]") {
		return netip.Addr{}, errors.New("unbalanced brackets")
	} else if strings.Count(trimmed, ":") == 1 {
		host, port, err := net.SplitHostPort(trimmed)
		if err != nil {
			return netip.Addr{}, err
		}
		if !isValidPort(port) {
			return netip.Addr{}, errors.New("invalid port")
		}
		trimmed = host
	}
	if strings.Contains(trimmed, "%") {
		return netip.Addr{}, errors.New("IPv6 zone ID forbidden")
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Addr{}, err
	}
	if bracketed && !addr.Is6() {
		return netip.Addr{}, errors.New("brackets only valid for IPv6")
	}
	if addr.Zone() != "" {
		return netip.Addr{}, errors.New("IPv6 zone ID forbidden")
	}
	return addr.Unmap(), nil
}

func resolveForwardedProto(values []string) (string, bool) {
	if len(values) == 0 {
		return "", false
	}
	selected := ""
	for _, line := range values {
		parts := strings.Split(line, ",")
		lineProto := ""
		for i, part := range parts {
			tok := strings.ToLower(strings.TrimSpace(part))
			if tok != "http" && tok != "https" {
				return "", false
			}
			if i == 0 {
				lineProto = tok
			}
		}
		if selected == "" {
			selected = lineProto
		} else if selected != lineProto {
			return "", false
		}
	}
	return selected, selected != ""
}

func resolveForwardedHost(values []string) (string, bool) {
	if len(values) == 0 {
		return "", false
	}
	selected := ""
	for _, line := range values {
		parts := strings.Split(line, ",")
		lineHost := ""
		for i, part := range parts {
			tok := strings.ToLower(strings.TrimSpace(part))
			if !isValidForwardedHost(tok) {
				return "", false
			}
			if i == 0 {
				lineHost = tok
			}
		}
		if selected == "" {
			selected = lineHost
		} else if selected != lineHost {
			return "", false
		}
	}
	return selected, selected != ""
}

func isValidForwardedHost(h string) bool {
	if h == "" || len(h) > 260 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
		switch c {
		case '@', '?', '#', '/', '\\', '%':
			return false
		}
	}
	if strings.HasPrefix(h, "[") {
		var ipLiteral string
		if strings.HasSuffix(h, "]") {
			ipLiteral = h[1 : len(h)-1]
			if strings.ContainsAny(ipLiteral, "[]") {
				return false
			}
		} else {
			host, port, err := net.SplitHostPort(h)
			if err != nil || !isValidPort(port) {
				return false
			}
			ipLiteral = host
		}
		addr, err := netip.ParseAddr(ipLiteral)
		return err == nil && addr.Is6() && addr.Zone() == ""
	}
	if strings.ContainsAny(h, "[]") {
		return false
	}
	host := h
	if colons := strings.Count(h, ":"); colons > 1 {
		return false
	} else if colons == 1 {
		var port string
		var err error
		host, port, err = net.SplitHostPort(h)
		if err != nil || !isValidPort(port) {
			return false
		}
	}
	if host == "" || len(host) > 253 {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Is4()
	}
	return isValidHostname(host)
}

func isValidHostname(host string) bool {
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlpha := c >= 'a' && c <= 'z'
			isDigit := c >= '0' && c <= '9'
			if !isAlpha && !isDigit && c != '-' {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

func isValidPort(port string) bool {
	if len(port) == 0 || len(port) > 5 || port[0] == '0' {
		return false
	}
	val := 0
	for i := 0; i < len(port); i++ {
		c := port[i]
		if c < '0' || c > '9' {
			return false
		}
		val = val*10 + int(c-'0')
	}
	return val >= 1 && val <= 65535
}
