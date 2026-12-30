// Package adapter implements protocol-specific inference adapters and SSRF-safe
// HTTP transport for Dewee Router OSS using only the Go standard library.
package adapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// DefaultMaxResponseBytes bounds non-streaming upstream responses (4 MiB) to
// prevent memory exhaustion from misbehaving or malicious upstreams.
const DefaultMaxResponseBytes int64 = 4 << 20

// DefaultMaxErrorBodyBytes bounds redacted error body excerpts.
const DefaultMaxErrorBodyBytes int64 = 4096

// ErrBlockedDestination is returned when an outbound connection attempts to dial
// a private, loopback, link-local, metadata or reserved CIDR without explicit opt-in.
var ErrBlockedDestination = errors.New("ssrf: blocked destination")

// ErrCrossOriginRedirect is returned when an upstream redirects to a different origin,
// preventing Authorization headers from leaking across hosts/schemes/ports.
var ErrCrossOriginRedirect = errors.New("ssrf: cross-origin redirect refused")

var (
	blockedCIDRs   []*net.IPNet
	nat64WellKnown *net.IPNet
	sixToFour      *net.IPNet
)

func init() {
	cidrs := []string{
		"127.0.0.0/8",
		"::1/128",
		"169.254.0.0/16",
		"fe80::/10",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"fc00::/7",
		"100.64.0.0/10",
		"224.0.0.0/4",
		"ff00::/8",
		"0.0.0.0/8",
		"::/96",
		"192.0.0.0/24",
		"198.18.0.0/15",
		"64:ff9b:1::/48",
	}
	for _, raw := range cidrs {
		_, ipNet, err := net.ParseCIDR(raw)
		if err != nil {
			panic(fmt.Sprintf("adapter: bad CIDR %q: %v", raw, err))
		}
		blockedCIDRs = append(blockedCIDRs, ipNet)
	}
	_, nat64WellKnown, _ = net.ParseCIDR("64:ff9b::/96")
	_, sixToFour, _ = net.ParseCIDR("2002::/16")
}

// IsBlockedIP reports whether ip falls inside a blocked private/reserved CIDR
// or is a NAT64 / 6to4 IPv6 address embedding a blocked IPv4 destination.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	for _, cidr := range blockedCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	if embedded := embeddedIPv4(ip); embedded != nil {
		return IsBlockedIP(embedded)
	}
	return false
}

func embeddedIPv4(ip net.IP) net.IP {
	if ip.To4() != nil {
		return nil
	}
	ip16 := ip.To16()
	if ip16 == nil {
		return nil
	}
	switch {
	case nat64WellKnown.Contains(ip16):
		return net.IPv4(ip16[12], ip16[13], ip16[14], ip16[15])
	case sixToFour.Contains(ip16):
		return net.IPv4(ip16[2], ip16[3], ip16[4], ip16[5])
	default:
		return nil
	}
}

// SameOrigin reports whether two URLs share scheme, lowercase host and effective port.
func SameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "socks5", "socks5h":
		return "1080"
	case "http":
		return "80"
	default:
		return ""
	}
}

// SameOriginRedirects rejects redirects across origins and caps redirect hops.
func SameOriginRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("stopped after 5 redirects")
	}
	if len(via) > 0 && !SameOrigin(via[0].URL, req.URL) {
		return fmt.Errorf("%w: %s -> %s", ErrCrossOriginRedirect, via[0].URL.Host, req.URL.Host)
	}
	return nil
}

// Shared pooled transports preserve HTTP keep-alive connection pooling and avoid
// leaking a fresh *http.Transport per attempt.
var guardedPooledTransport = sync.OnceValue(func() *http.Transport {
	proxies := envProxyDialAddrs()
	plainDialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	guardedDialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   refuseBlockedDial,
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if proxies[strings.ToLower(addr)] {
				return plainDialer.DialContext(ctx, network, addr)
			}
			return guardedDialer.DialContext(ctx, network, addr)
		},
	}
})

var unguardedPooledTransport = sync.OnceValue(func() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
})

// NewSafeHTTPClient builds a stdlib-only HTTP client backed by a shared pooled
// transport that enforces same-origin redirects and (when blockPrivate is true)
// refuses blocked CIDRs at dial time via net.Dialer.Control to defeat DNS rebinding.
func NewSafeHTTPClient(timeout time.Duration, blockPrivate bool) *http.Client {
	transport := unguardedPooledTransport()
	if blockPrivate {
		transport = guardedPooledTransport()
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: SameOriginRedirects,
	}
}

func refuseBlockedDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: invalid address", ErrBlockedDestination)
	}
	ip := net.ParseIP(host)
	if ip == nil || IsBlockedIP(ip) {
		return fmt.Errorf("%w: %s", ErrBlockedDestination, host)
	}
	return nil
}

func envProxyDialAddrs() map[string]bool {
	addrs := make(map[string]bool)
	for _, key := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			u, err = url.Parse("http://" + raw)
			if err != nil || u.Host == "" {
				continue
			}
		}
		port := effectivePort(u)
		if port == "" {
			port = "80"
		}
		addrs[strings.ToLower(net.JoinHostPort(u.Hostname(), port))] = true
	}
	return addrs
}

// ReadBounded reads up to limit bytes and reports whether the body exceeded limit.
func ReadBounded(r io.Reader, limit int64) ([]byte, bool, error) {
	if limit <= 0 {
		limit = DefaultMaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

// ReadRedactedErrorBody reads a bounded error body and strips any known secret values.
func ReadRedactedErrorBody(r io.Reader, secrets ...string) string {
	data, _, _ := ReadBounded(r, DefaultMaxErrorBodyBytes)
	text := strings.TrimSpace(string(data))
	for _, secret := range secrets {
		if secret != "" && len(secret) >= 4 {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return text
}

// TruncateRunes truncates s to at most maxRunes Unicode code points without
// splitting multi-byte UTF-8 sequences.
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx] + "..."
		}
		count++
	}
	return s
}

// ParseRetryAfter parses an HTTP Retry-After header (seconds or HTTP-date).
func ParseRetryAfter(header string) time.Duration {
	h := strings.TrimSpace(header)
	if h == "" {
		return 0
	}
	if secs, err := strconv.ParseUint(h, 10, 63); err == nil && secs <= (1<<63-1)/uint64(time.Second) {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}
