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
	"time"
)

const (
	DefaultTimeout      = 15 * time.Second
	DefaultMaxRedirects = 5
)

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "This host on this network" (RFC 1122)
	netip.MustParsePrefix("10.0.0.0/8"),      // RFC 1918 private
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT (RFC 6598)
	netip.MustParsePrefix("127.0.0.0/8"),     // IPv4 loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // IPv4 link-local
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918 private
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918 private
	netip.MustParsePrefix("224.0.0.0/4"),     // IPv4 multicast
	netip.MustParsePrefix("255.255.255.255/32"), // IPv4 broadcast
	netip.MustParsePrefix("::/128"),          // IPv6 unspecified
	netip.MustParsePrefix("::1/128"),         // IPv6 loopback
	netip.MustParsePrefix("fc00::/7"),        // IPv6 ULA
	netip.MustParsePrefix("fe80::/10"),       // IPv6 link-local
	netip.MustParsePrefix("ff00::/8"),        // IPv6 multicast
}

// Options configures URL validation and SSRF-safe HTTP client behavior.
type Options struct {
	Timeout              time.Duration
	MaxRedirects         int
	AllowLoopbackForTest bool
	LookupIP             func(ctx context.Context, network, host string) ([]net.IP, error)
	DialContext          func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (o Options) normalized() Options {
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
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

func resolveAndValidateHost(ctx context.Context, host string, opts Options) ([]net.IP, error) {
	h := strings.TrimSpace(host)
	if h == "" {
		return nil, errors.New("empty host")
	}
	// Strip IPv6 brackets if caller passed them.
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")

	if addr, err := netip.ParseAddr(h); err == nil {
		addr = addr.Unmap().WithZone("")
		ip := net.IP(addr.AsSlice())
		if IsBlockedIP(ip, opts.AllowLoopbackForTest) {
			return nil, fmt.Errorf("blocked IP address %s", addr.String())
		}
		return []net.IP{ip}, nil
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
			return nil, fmt.Errorf("host %q resolved to invalid IP", h)
		}
		addr = addr.Unmap().WithZone("")
		norm := net.IP(addr.AsSlice())
		if IsBlockedIP(norm, opts.AllowLoopbackForTest) {
			return nil, fmt.Errorf("host %q resolved to blocked IP %s", h, addr.String())
		}
		valid = append(valid, norm)
	}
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
	_, err := parseAndValidateURL(ctx, rawURL, opts)
	return err
}

func parseAndValidateURL(ctx context.Context, rawURL string, opts Options) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("empty URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("disallowed URL scheme %q (only http/https allowed)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("URL is missing host")
	}
	if _, err := resolveAndValidateHost(ctx, host, opts); err != nil {
		return nil, err
	}
	return u, nil
}

// NewSafeHTTPClient builds an *http.Client that enforces http/https schemes,
// validates DNS resolution on every redirect hop (up to MaxRedirects), and
// re-resolves & pins the validated IP in DialContext to defeat DNS rebinding.
// Implicit environment proxies are disabled so proxy env vars cannot bypass checks.
func NewSafeHTTPClient(opts Options) *http.Client {
	opts = opts.normalized()
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.Proxy = nil
	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		ips, err := resolveAndValidateHost(ctx, host, opts)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			target := net.JoinHostPort(ip.String(), port)
			conn, dialErr := opts.DialContext(ctx, network, target)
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
			if _, err := parseAndValidateURL(req.Context(), req.URL.String(), opts); err != nil {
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
