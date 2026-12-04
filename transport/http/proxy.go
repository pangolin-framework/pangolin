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
			prefixes = append(prefixes, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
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
	addr = addr.Unmap()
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

	if cr.trustFwdProto {
		if proto := firstHeaderToken(req.Header.Get("X-Forwarded-Proto")); proto == "https" || proto == "http" {
			info.Scheme = proto
		}
	}
	if cr.trustFwdHost {
		if h := firstHeaderToken(req.Header.Get("X-Forwarded-Host")); h != "" && !strings.ContainsAny(h, "/\\ \t\r\n") {
			info.Host = h
		}
	}

	// Collect all X-Forwarded-For values in header order and peel right-to-left.
	xffValues := req.Header.Values("X-Forwarded-For")
	if len(xffValues) > 0 {
		var hops []string
		for _, line := range xffValues {
			for _, part := range strings.Split(line, ",") {
				trimmed := strings.TrimSpace(part)
				if trimmed != "" {
					hops = append(hops, trimmed)
				}
			}
		}
		if len(hops) > 0 {
			var leftmostValid netip.Addr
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
					return info
				}
			}
			// Every hop in XFF was a trusted proxy; use the leftmost valid hop.
			if leftmostValid.IsValid() {
				info.IP = leftmostValid
				info.Trusted = true
				return info
			}
		}
	}

	if cr.trustXRealIP {
		if raw := strings.TrimSpace(req.Header.Get("X-Real-IP")); raw != "" {
			if addr, err := parseIPToken(raw); err == nil {
				info.IP = addr
				info.Trusted = true
				return info
			}
		}
	}

	return info
}

// ClientMiddleware resolves ClientInfo for every request and binds it into the
// request context via a package-private ambient.Var.
func ClientMiddleware(resolver *ClientResolver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if next == nil {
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
	host, _, err := net.SplitHostPort(trimmed)
	if err == nil {
		trimmed = host
	}
	addr, err := parseIPToken(trimmed)
	if err != nil {
		return netip.Addr{}
	}
	return addr
}

func parseIPToken(raw string) (netip.Addr, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return netip.Addr{}, err
	}
	return addr.Unmap(), nil
}

func firstHeaderToken(v string) string {
	if idx := strings.IndexByte(v, ','); idx >= 0 {
		v = v[:idx]
	}
	return strings.ToLower(strings.TrimSpace(v))
}
