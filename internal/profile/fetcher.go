package profile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"starline/internal/netguard"
	"starline/internal/redact"
	"starline/internal/yamlguard"
)

const (
	// DefaultMaxBodyBytes caps downloaded subscription YAML size (10 MiB).
	DefaultMaxBodyBytes int64 = 10 << 20
	// DefaultUserAgent is a generic Clash-compatible client User-Agent.
	DefaultUserAgent = "clash.meta/1.19 starline/1.0"

	defaultMaxRetries     = 2
	defaultRetryBaseDelay = 250 * time.Millisecond
	maxRetryAfter         = 30 * time.Second
)

// FetchResult holds the result of a remote subscription HTTP fetch.
type FetchResult struct {
	Body         []byte    `json:"-"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"last_modified,omitempty"`
	NotModified  bool      `json:"not_modified"`
	StatusCode   int       `json:"status_code"`
	Userinfo     Userinfo  `json:"userinfo"`
	ContentType  string    `json:"content_type,omitempty"`
	FetchedAt    time.Time `json:"fetched_at"`
}

// Unchanged lets providers without conditional GET support update quota and
// timestamps without reloading a byte-identical profile. If the previous copy
// cannot be decrypted, the new download must still be saved.
func (r FetchResult) Unchanged(cached []byte, decrypt func([]byte) ([]byte, error)) bool {
	if r.NotModified {
		return true
	}
	if len(cached) == 0 || len(r.Body) == 0 || decrypt == nil {
		return false
	}
	previous, err := decrypt(cached)
	return err == nil && bytes.Equal(r.Body, previous)
}

// Fetcher downloads remote subscriptions via netguard's SSRF-safe HTTP client.
type Fetcher struct {
	opts           netguard.Options
	client         *http.Client
	maxBodyBytes   int64
	maxRetries     int
	retryBaseDelay time.Duration

	mu               sync.RWMutex
	defaultUA        string
	fallbackProxyURL string
	fallbackClient   *http.Client
}

// NewFetcher constructs a Fetcher backed by netguard.NewSafeHTTPClient with
// per-hop redirect validation, DNS rebinding protection, and a strict body limit.
func NewFetcher(opts netguard.Options, maxBodyBytes int64) *Fetcher {
	if maxBodyBytes <= 0 {
		maxBodyBytes = DefaultMaxBodyBytes
	}
	return &Fetcher{
		opts:           opts,
		client:         netguard.NewSafeHTTPClient(opts),
		maxBodyBytes:   maxBodyBytes,
		maxRetries:     defaultMaxRetries,
		retryBaseDelay: defaultRetryBaseDelay,
		defaultUA:      DefaultUserAgent,
	}
}

// SetDefaultUserAgent overrides the default User-Agent header sent when a fetch
// call does not provide a per-profile User-Agent.
func (f *Fetcher) SetDefaultUserAgent(ua string) {
	if s := strings.TrimSpace(ua); s != "" {
		f.mu.Lock()
		f.defaultUA = s
		f.mu.Unlock()
	}
}

func (f *Fetcher) getDefaultUserAgent() string {
	f.mu.RLock()
	ua := f.defaultUA
	f.mu.RUnlock()
	return ua
}

// SetFallbackProxyURL configures an optional explicit loopback proxy URL used
// only when a direct subscription fetch fails with a network error (never on
// SSRF blocks, HTTP 4xx/5xx, or context cancellation). Environment proxy vars
// are never honored. Passing an empty string clears the fallback proxy.
// Only http, https, and socks5 URLs targeting localhost or a loopback IP are accepted.
func (f *Fetcher) SetFallbackProxyURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		f.mu.Lock()
		f.fallbackProxyURL = ""
		f.fallbackClient = nil
		f.mu.Unlock()
		return nil
	}

	u, err := validateLoopbackProxyURL(raw)
	if err != nil {
		return err
	}

	timeout := f.opts.Timeout
	if timeout <= 0 {
		timeout = netguard.DefaultTimeout
	}
	maxRedirects := f.opts.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = netguard.DefaultMaxRedirects
	}
	allowLoopback := f.opts.AllowLoopbackForTest

	base := http.DefaultTransport.(*http.Transport).Clone()
	base.Proxy = http.ProxyURL(u)
	base.DialContext = (&net.Dialer{
		Timeout:   netguard.DefaultPerIPDialTimeout,
		KeepAlive: 30 * time.Second,
	}).DialContext

	client := &http.Client{
		Timeout:   timeout,
		Transport: base,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			if err := validateFallbackTargetURL(req.URL, allowLoopback); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}

	f.mu.Lock()
	f.fallbackProxyURL = u.String()
	f.fallbackClient = client
	f.mu.Unlock()
	return nil
}

func (f *Fetcher) getFallbackClient() *http.Client {
	f.mu.RLock()
	c := f.fallbackClient
	f.mu.RUnlock()
	return c
}

func validateLoopbackProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("fallback proxy URL is invalid")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "socks5" {
		return nil, fmt.Errorf("disallowed fallback proxy scheme %q (only http/https/socks5 allowed)", u.Scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return nil, errors.New("fallback proxy URL is missing host")
	}
	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("fallback proxy URL has invalid port")
		}
	} else if scheme == "socks5" {
		return nil, errors.New("socks5 fallback proxy URL must specify a port")
	}

	if !isLoopbackHost(host) {
		return nil, errors.New("fallback proxy URL must target loopback address (localhost, 127.0.0.0/8, or ::1)")
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.Unmap().WithZone("").IsLoopback()
}

func validateFallbackTargetURL(u *url.URL, allowLoopback bool) error {
	if u == nil {
		return fmt.Errorf("%w: empty URL", netguard.ErrBlocked)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: disallowed URL scheme %q", netguard.ErrBlocked, u.Scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return fmt.Errorf("%w: URL is missing host", netguard.ErrBlocked)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		ip := net.IP(addr.Unmap().WithZone("").AsSlice())
		if netguard.IsBlockedIP(ip, allowLoopback) {
			return fmt.Errorf("%w: IP address %s", netguard.ErrBlocked, addr.Unmap().String())
		}
		return nil
	}
	if !allowLoopback {
		lower := strings.ToLower(strings.TrimSuffix(host, "."))
		if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || strings.HasSuffix(lower, ".local") {
			return fmt.Errorf("%w: local host %q", netguard.ErrBlocked, host)
		}
	}
	return nil
}

func scrubURLFromText(msg, targetURL string) string {
	if targetURL == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, targetURL, "[REDACTED_URL]")
	if u, parseErr := url.Parse(targetURL); parseErr == nil {
		if u.RawQuery != "" {
			msg = strings.ReplaceAll(msg, u.RawQuery, "[REDACTED]")
		}
		if u.Path != "" && u.Path != "/" {
			msg = strings.ReplaceAll(msg, u.Path, "/[REDACTED]")
		}
	}
	return msg
}

// sanitizeFetchErr redacts any secret query strings, subscription paths, userinfo,
// tokens, or literal rawURL / redirect URL occurrences from HTTP error messages.
func sanitizeFetchErr(rawURL string, err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	msg = scrubURLFromText(msg, rawURL)
	var uErr *url.Error
	if errors.As(err, &uErr) && uErr.URL != "" && uErr.URL != rawURL {
		msg = scrubURLFromText(msg, uErr.URL)
	}
	return redact.Text(msg)
}

func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func parseRetryAfter(resp *http.Response, maxDelay time.Duration) (time.Duration, bool) {
	if resp == nil {
		return 0, false
	}
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return 0, false
	}
	var d time.Duration
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if secs < 0 {
			secs = 0
		}
		if maxDelay > 0 && secs > int64(maxDelay/time.Second) {
			return maxDelay, true
		}
		if secs > int64(math.MaxInt64/int64(time.Second)) {
			return time.Duration(math.MaxInt64), true
		}
		d = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(raw); err == nil {
		d = time.Until(t)
		if d < 0 {
			d = 0
		}
	} else {
		return 0, false
	}
	if maxDelay > 0 && d > maxDelay {
		d = maxDelay
	}
	return d, true
}

func isRetryableErr(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, netguard.ErrBlocked) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "forcibly closed") ||
		strings.Contains(lower, "unexpected eof")
}

func isNetworkFallbackEligible(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, netguard.ErrBlocked) {
		return false
	}
	if strings.Contains(err.Error(), "stopped after") {
		return false
	}
	return true
}

func jitteredRetryDelay(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	if attempt < 1 {
		attempt = 1
	}
	d := base * time.Duration(1<<uint(attempt-1))
	// Apply ±25% jitter.
	factor := 0.75 + rand.Float64()*0.5
	return time.Duration(float64(d) * factor)
}

func waitRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (f *Fetcher) buildRequest(ctx context.Context, rawURL, etag, lastModified, userAgent string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = f.getDefaultUserAgent()
	}
	req.Header.Set("User-Agent", ua)
	if etag = strings.TrimSpace(etag); etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastModified = strings.TrimSpace(lastModified); lastModified != "" {
		req.Header.Set("If-Modified-Since", lastModified)
	}
	return req, nil
}

// Fetch downloads a remote subscription with optional ETag conditional GET,
// User-Agent selection, body size cap, and redacted error reporting.
func (f *Fetcher) Fetch(ctx context.Context, rawURL, etag, userAgent string) (FetchResult, error) {
	return f.FetchConditional(ctx, rawURL, etag, "", userAgent)
}

// FetchConditional downloads a remote subscription with optional ETag
// (If-None-Match) and Last-Modified (If-Modified-Since) conditional GET headers,
// jittered retries on transient errors, optional loopback proxy fallback on
// direct network failures, body size cap, and redacted error reporting.
func (f *Fetcher) FetchConditional(ctx context.Context, rawURL, etag, lastModified, userAgent string) (FetchResult, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return FetchResult{}, errors.New("subscription URL is empty")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return FetchResult{}, errors.New("subscription URL is invalid")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return FetchResult{}, fmt.Errorf("disallowed subscription URL scheme %q", parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return FetchResult{}, errors.New("subscription URL is missing host")
	}
	etag = strings.TrimSpace(etag)
	lastModified = strings.TrimSpace(lastModified)

	var lastErr error
	var retryDelay time.Duration
	for attempt := 0; attempt <= f.maxRetries; attempt++ {
		if attempt > 0 {
			if err := waitRetry(ctx, retryDelay); err != nil {
				return FetchResult{}, fmt.Errorf("fetch subscription from %s: %s", parsed.Host, sanitizeFetchErr(rawURL, err))
			}
		}

		req, err := f.buildRequest(ctx, rawURL, etag, lastModified, userAgent)
		if err != nil {
			return FetchResult{}, fmt.Errorf("build subscription request: %s", sanitizeFetchErr(rawURL, err))
		}

		resp, err := f.client.Do(req)
		if err != nil {
			lastErr = err
			if isRetryableErr(ctx, err) && attempt < f.maxRetries {
				retryDelay = jitteredRetryDelay(f.retryBaseDelay, attempt+1)
				continue
			}
			break
		}

		if isRetryableStatus(resp.StatusCode) && attempt < f.maxRetries {
			if d, ok := parseRetryAfter(resp, maxRetryAfter); ok {
				retryDelay = d
			} else {
				retryDelay = jitteredRetryDelay(f.retryBaseDelay, attempt+1)
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			continue
		}

		return f.handleResponse(resp, parsed, rawURL, etag, lastModified)
	}

	if fbClient := f.getFallbackClient(); fbClient != nil && isNetworkFallbackEligible(ctx, lastErr) {
		if err := validateFallbackTargetURL(parsed, f.opts.AllowLoopbackForTest); err == nil {
			req, reqErr := f.buildRequest(ctx, rawURL, etag, lastModified, userAgent)
			if reqErr == nil {
				resp, fbErr := fbClient.Do(req)
				if fbErr == nil {
					return f.handleResponse(resp, parsed, rawURL, etag, lastModified)
				}
				return FetchResult{}, fmt.Errorf("fetch subscription from %s (fallback proxy failed): %s", parsed.Host, sanitizeFetchErr(rawURL, fbErr))
			}
		}
	}

	return FetchResult{}, fmt.Errorf("fetch subscription from %s: %s", parsed.Host, sanitizeFetchErr(rawURL, lastErr))
}

func (f *Fetcher) handleResponse(resp *http.Response, parsed *url.URL, rawURL, reqETag, reqLastModified string) (FetchResult, error) {
	defer resp.Body.Close()

	now := time.Now().UTC()
	respETag := strings.TrimSpace(resp.Header.Get("ETag"))
	respLM := strings.TrimSpace(resp.Header.Get("Last-Modified"))
	ui := ParseUserinfo(resp.Header.Get("Subscription-Userinfo"))
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))

	if resp.StatusCode == http.StatusNotModified {
		if reqETag == "" && reqLastModified == "" {
			return FetchResult{StatusCode: resp.StatusCode}, errors.New("unexpected HTTP 304 for an unconditional subscription request")
		}
		if respETag == "" {
			respETag = reqETag
		}
		if respLM == "" {
			respLM = reqLastModified
		}
		return FetchResult{
			ETag:         respETag,
			LastModified: respLM,
			NotModified:  true,
			StatusCode:   resp.StatusCode,
			Userinfo:     ui,
			ContentType:  contentType,
			FetchedAt:    now,
		}, nil
	}

	// A partial response can still parse as YAML while dropping the rest of a profile.
	if resp.StatusCode != http.StatusOK {
		return FetchResult{
			StatusCode:   resp.StatusCode,
			ETag:         respETag,
			LastModified: respLM,
			Userinfo:     ui,
			ContentType:  contentType,
			FetchedAt:    now,
		}, fmt.Errorf("fetch subscription from %s returned HTTP %d", parsed.Host, resp.StatusCode)
	}

	body, err := netguard.ReadLimited(resp.Body, f.maxBodyBytes)
	if err != nil {
		return FetchResult{
			StatusCode: resp.StatusCode,
			FetchedAt:  now,
		}, fmt.Errorf("read subscription body from %s: %s", parsed.Host, sanitizeFetchErr(rawURL, err))
	}
	if !validSubscription(body) {
		// Never include a YAML error, provider response or subscription URL in logs.
		return FetchResult{StatusCode: resp.StatusCode}, errors.New("expected a Mihomo YAML subscription with proxies or proxy-providers")
	}

	return FetchResult{
		Body:         body,
		ETag:         respETag,
		LastModified: respLM,
		NotModified:  false,
		StatusCode:   resp.StatusCode,
		Userinfo:     ui,
		ContentType:  contentType,
		FetchedAt:    now,
	}, nil
}

// Both the initial import and subsequent refreshes must reject error pages
// before saving their content or validators. Decode only the source fields.
// The compiler and kernel validate the full configuration on activation.
func validSubscription(body []byte) bool {
	type proxy struct {
		Name string `yaml:"name"`
		Type string `yaml:"type"`
	}
	var doc struct {
		Proxies   []proxy `yaml:"proxies"`
		Providers map[string]struct {
			Type    string  `yaml:"type"`
			URL     string  `yaml:"url"`
			Path    string  `yaml:"path"`
			Payload []proxy `yaml:"payload"`
		} `yaml:"proxy-providers"`
	}
	if err := yamlguard.UnmarshalSafe(body, &doc, yamlguard.Options{}); err != nil {
		return false
	}
	validProxies := func(proxies []proxy) bool {
		for _, p := range proxies {
			if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Type) == "" {
				return false
			}
		}
		return len(proxies) > 0
	}
	if len(doc.Proxies) > 0 && !validProxies(doc.Proxies) {
		return false
	}
	for name, p := range doc.Providers {
		if strings.TrimSpace(name) == "" {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(p.Type)) {
		case "http":
			if strings.TrimSpace(p.URL) == "" {
				return false
			}
		case "file":
			if strings.TrimSpace(p.Path) == "" {
				return false
			}
		case "inline":
			if !validProxies(p.Payload) {
				return false
			}
		default:
			return false
		}
	}
	return len(doc.Proxies) > 0 || len(doc.Providers) > 0
}
