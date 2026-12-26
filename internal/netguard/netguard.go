package netguard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultTimeout            = 15 * time.Second
	DefaultPerIPDialTimeout   = 4 * time.Second
	DefaultDNSCacheTTL        = 10 * time.Second
	DefaultMaxRedirects       = 5
	defaultDNSCacheMaxEntries = 256
)

// ErrBlocked marks requests, hosts, schemes, or IP addresses rejected by SSRF policy.
var ErrBlocked = errors.New("blocked by netguard")

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // "This host on this network" (RFC 1122)
	netip.MustParsePrefix("10.0.0.0/8"),         // RFC 1918 private
	netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT (RFC 6598)
	netip.MustParsePrefix("127.0.0.0/8"),        // IPv4 loopback
	netip.MustParsePrefix("169.254.0.0/16"),     // IPv4 link-local
	netip.MustParsePrefix("172.16.0.0/12"),      // RFC 1918 private
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments (RFC 6890)
	netip.MustParsePrefix("192.0.2.0/24"),       // TEST-NET-1 (RFC 5737)
	netip.MustParsePrefix("192.168.0.0/16"),     // RFC 1918 private
	// Note: 198.18.0.0/15 is deliberately NOT blocked because Mihomo TUN fake-ip resolves public domains into it.
	netip.MustParsePrefix("198.51.100.0/24"),    // TEST-NET-2 (RFC 5737)
	netip.MustParsePrefix("203.0.113.0/24"),     // TEST-NET-3 (RFC 5737)
	netip.MustParsePrefix("224.0.0.0/4"),        // IPv4 multicast
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved for future use (RFC 1112)
	netip.MustParsePrefix("255.255.255.255/32"), // IPv4 broadcast
	netip.MustParsePrefix("::/96"),              // Deprecated IPv4-compatible IPv6 (incl. :: and ::1)
	netip.MustParsePrefix("::1/128"),            // IPv6 loopback
	netip.MustParsePrefix("64:ff9b::/96"),       // NAT64 well-known prefix (RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"),     // NAT64 local-use prefix (RFC 8215)
	netip.MustParsePrefix("2001::/32"),          // Teredo tunneling (RFC 4380)
	netip.MustParsePrefix("2002::/16"),          // 6to4 tunneling (RFC 3056)
	netip.MustParsePrefix("fc00::/7"),           // IPv6 ULA
	netip.MustParsePrefix("fe80::/10"),          // IPv6 link-local
	netip.MustParsePrefix("ff00::/8"),           // IPv6 multicast
}

// Options configures URL validation and SSRF-safe HTTP client behavior.
type Options struct {
	Timeout              time.Duration
	PerIPDialTimeout     time.Duration // 0 defaults to DefaultPerIPDialTimeout; <0 disables sub-timeout.
	DNSCacheTTL          time.Duration // 0 defaults to DefaultDNSCacheTTL; <0 disables caching.
	MaxRedirects         int
	AllowLoopbackForTest bool
	LookupIP             func(ctx context.Context, network, host string) ([]net.IP, error)
	DialContext          func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (o Options) normalized() Options {
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.PerIPDialTimeout == 0 {
		o.PerIPDialTimeout = DefaultPerIPDialTimeout
	}
	if o.DNSCacheTTL == 0 {
		o.DNSCacheTTL = DefaultDNSCacheTTL
	}
	if o.MaxRedirects <= 0 {
		o.MaxRedirects = DefaultMaxRedirects
	}
	if o.LookupIP == nil {
		o.LookupIP = net.DefaultResolver.LookupIP
	}
	if o.DialContext == nil {
		d := &net.Dialer{
			Timeout:   o.Timeout,
			KeepAlive: 30 * time.Second,
		}
		o.DialContext = d.DialContext
	}
	return o
}

type ipCacheEntry struct {
	ips       []net.IP
	expiresAt time.Time
}

// ipCache stores validated public IP resolutions for a short TTL per HTTP client
// so CheckRedirect and DialContext do not perform duplicate DNS lookups on each hop.
// It is strictly bounded and never caches blocked or failed lookups.
type ipCache struct {
	ttl        time.Duration
	maxEntries int
	nowFn      func() time.Time

	mu      sync.Mutex
	entries map[string]ipCacheEntry
}

func newIPCache(ttl time.Duration, maxEntries int, nowFn func() time.Time) *ipCache {
	if ttl <= 0 || maxEntries <= 0 {
		return nil
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &ipCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		nowFn:      nowFn,
		entries:    make(map[string]ipCacheEntry),
	}
}

func cloneIPs(in []net.IP) []net.IP {
	out := make([]net.IP, len(in))
	for i, ip := range in {
		cp := make(net.IP, len(ip))
		copy(cp, ip)
		out[i] = cp
	}
	return out
}

func (c *ipCache) get(host string) ([]net.IP, bool) {
	if c == nil {
		return nil, false
	}
	key := strings.ToLower(host)
	now := c.nowFn()
	c.mu.Lock()
	entry, ok := c.entries[key]
	if !ok {
		c.mu.Unlock()
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		c.mu.Unlock()
		return nil, false
	}
	c.mu.Unlock()
	return cloneIPs(entry.ips), true
}

func (c *ipCache) set(host string, ips []net.IP) {
	if c == nil || len(ips) == 0 {
		return
	}
	key := strings.ToLower(host)
	now := c.nowFn()
	c.mu.Lock()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		for k, v := range c.entries {
			if !now.Before(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxEntries {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range c.entries {
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = v.expiresAt
				}
			}
			if oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[key] = ipCacheEntry{
		ips:       cloneIPs(ips),
		expiresAt: now.Add(c.ttl),
	}
	c.mu.Unlock()
}

// IsBlockedIP reports whether ip falls into any non-public / SSRF-dangerous range.
// IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1) are unmapped before checking.
func IsBlockedIP(ip net.IP, allowLoopback bool) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap().WithZone("")
	if !addr.IsValid() {
		return true
	}
	if allowLoopback && addr.IsLoopback() {
		return false
	}
	if addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsPrivate() {
		return true
	}
	for _, pfx := range blockedPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func resolveAndValidateHost(ctx context.Context, host string, opts Options, cache *ipCache) ([]net.IP, error) {
	h := strings.TrimSpace(host)
	if h == "" {
		return nil, fmt.Errorf("%w: empty host", ErrBlocked)
	}
	// Strip IPv6 brackets if caller passed them.
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")

	if addr, err := netip.ParseAddr(h); err == nil {
		addr = addr.Unmap().WithZone("")
		ip := net.IP(addr.AsSlice())
		if IsBlockedIP(ip, opts.AllowLoopbackForTest) {
			return nil, fmt.Errorf("%w: IP address %s", ErrBlocked, addr.String())
		}
		return []net.IP{ip}, nil
	}

	if cached, ok := cache.get(h); ok {
		return cached, nil
	}

	ips, err := opts.LookupIP(ctx, "ip", h)
	if err != nil {
		return nil, fmt.Errorf("resolve host %q: %w", h, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("host %q resolved to no IP addresses", h)
	}
	valid := make([]net.IP, 0, len(ips))
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return nil, fmt.Errorf("%w: host %q resolved to invalid IP", ErrBlocked, h)
		}
		addr = addr.Unmap().WithZone("")
		norm := net.IP(addr.AsSlice())
		if IsBlockedIP(norm, opts.AllowLoopbackForTest) {
			return nil, fmt.Errorf("%w: host %q resolved to blocked IP %s", ErrBlocked, h, addr.String())
		}
		valid = append(valid, norm)
	}
	cache.set(h, valid)
	return valid, nil
}

// ValidateURL verifies that rawURL uses http or https and resolves only to
// allowed public IP addresses.
func ValidateURL(ctx context.Context, rawURL string) error {
	return ValidateURLWithOptions(ctx, rawURL, Options{})
}

// ValidateURLWithOptions verifies rawURL against opts.
func ValidateURLWithOptions(ctx context.Context, rawURL string, opts Options) error {
	opts = opts.normalized()
	_, err := parseAndValidateURL(ctx, rawURL, opts, nil)
	return err
}

func parseAndValidateURL(ctx context.Context, rawURL string, opts Options, cache *ipCache) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrBlocked)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: disallowed URL scheme %q (only http/https allowed)", ErrBlocked, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: URL is missing host", ErrBlocked)
	}
	if _, err := resolveAndValidateHost(ctx, host, opts, cache); err != nil {
		return nil, err
	}
	return u, nil
}

func dialOneIP(ctx context.Context, dialFn func(context.Context, string, string) (net.Conn, error), perIPTimeout time.Duration, network, target string) (net.Conn, error) {
	if perIPTimeout > 0 {
		attemptCtx, cancel := context.WithTimeout(ctx, perIPTimeout)
		defer cancel()
		return dialFn(attemptCtx, network, target)
	}
	return dialFn(ctx, network, target)
}

// NewSafeHTTPClient builds an *http.Client that enforces http/https schemes,
// validates DNS resolution on every redirect hop (up to MaxRedirects), caches
// validated IP sets briefly per client to avoid duplicate lookups across
// CheckRedirect and DialContext, pins the validated IP in DialContext to defeat
// DNS rebinding, and bounds each per-IP dial attempt so a single blackholed
// address cannot consume the entire client timeout.
// Implicit environment proxies are disabled so proxy env vars cannot bypass checks.
func NewSafeHTTPClient(opts Options) *http.Client {
	opts = opts.normalized()
	cache := newIPCache(opts.DNSCacheTTL, defaultDNSCacheMaxEntries, time.Now)

	base := http.DefaultTransport.(*http.Transport).Clone()
	base.Proxy = nil
	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		ips, err := resolveAndValidateHost(ctx, host, opts, cache)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			target := net.JoinHostPort(ip.String(), port)
			conn, dialErr := dialOneIP(ctx, opts.DialContext, opts.PerIPDialTimeout, network, target)
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}

	return &http.Client{
		Timeout:   opts.Timeout,
		Transport: base,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= opts.MaxRedirects {
				return fmt.Errorf("stopped after %d redirects", opts.MaxRedirects)
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
				return fmt.Errorf("redirect blocked: %w: HTTPS to HTTP downgrade disallowed", ErrBlocked)
			}
			if _, err := parseAndValidateURL(req.Context(), req.URL.String(), opts, cache); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
}

// ReadLimited reads all bytes from r up to maxBytes. If r yields more than
// maxBytes bytes, it returns an error rather than truncating silently.
func ReadLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil reader")
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid maxBytes %d", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response body exceeds limit of %d bytes", maxBytes)
	}
	return data, nil
}
