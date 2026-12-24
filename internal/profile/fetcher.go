package profile

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"starline/internal/netguard"
	"starline/internal/redact"
)

const (
	// DefaultMaxBodyBytes caps downloaded subscription YAML size (10 MiB).
	DefaultMaxBodyBytes int64 = 10 << 20
	// DefaultUserAgent is a generic Clash-compatible client User-Agent.
	DefaultUserAgent = "clash.meta/1.19 starline/1.0"
)

// FetchResult holds the result of a remote subscription HTTP fetch.
type FetchResult struct {
	Body        []byte    `json:"-"`
	ETag        string    `json:"etag,omitempty"`
	NotModified bool      `json:"not_modified"`
	StatusCode  int       `json:"status_code"`
	Userinfo    Userinfo  `json:"userinfo"`
	ContentType string    `json:"content_type,omitempty"`
	FetchedAt   time.Time `json:"fetched_at"`
}

// Fetcher downloads remote subscriptions via netguard's SSRF-safe HTTP client.
type Fetcher struct {
	client       *http.Client
	maxBodyBytes int64
	defaultUA    string
}

// NewFetcher constructs a Fetcher backed by netguard.NewSafeHTTPClient with
// per-hop redirect validation, DNS rebinding protection, and a strict body limit.
func NewFetcher(opts netguard.Options, maxBodyBytes int64) *Fetcher {
	if maxBodyBytes <= 0 {
		maxBodyBytes = DefaultMaxBodyBytes
	}
	return &Fetcher{
		client:       netguard.NewSafeHTTPClient(opts),
		maxBodyBytes: maxBodyBytes,
		defaultUA:    DefaultUserAgent,
	}
}

// SetDefaultUserAgent overrides the default User-Agent header sent when a fetch
// call does not provide a per-profile User-Agent.
func (f *Fetcher) SetDefaultUserAgent(ua string) {
	if s := strings.TrimSpace(ua); s != "" {
		f.defaultUA = s
	}
}

// sanitizeFetchErr redacts any secret query strings, subscription paths, userinfo,
// tokens, or literal rawURL occurrences from HTTP error messages.
func sanitizeFetchErr(rawURL string, err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if rawURL != "" {
		msg = strings.ReplaceAll(msg, rawURL, "[REDACTED_URL]")
		if u, parseErr := url.Parse(rawURL); parseErr == nil {
			if u.RawQuery != "" {
				msg = strings.ReplaceAll(msg, u.RawQuery, "[REDACTED]")
			}
			if u.Path != "" && u.Path != "/" {
				msg = strings.ReplaceAll(msg, u.Path, "/[REDACTED]")
			}
		}
	}
	return redact.Text(msg)
}

// Fetch downloads a remote subscription with optional ETag conditional GET,
// User-Agent selection, body size cap, and redacted error reporting.
func (f *Fetcher) Fetch(ctx context.Context, rawURL, etag, userAgent string) (FetchResult, error) {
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

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return FetchResult{}, fmt.Errorf("build subscription request: %s", sanitizeFetchErr(rawURL, err))
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = f.defaultUA
	}
	req.Header.Set("User-Agent", ua)
	if etag = strings.TrimSpace(etag); etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return FetchResult{}, fmt.Errorf("fetch subscription from %s: %s", parsed.Host, sanitizeFetchErr(rawURL, err))
	}
	defer resp.Body.Close()

	now := time.Now().UTC()
	respETag := strings.TrimSpace(resp.Header.Get("ETag"))
	if respETag == "" {
		respETag = etag
	}
	ui := ParseUserinfo(resp.Header.Get("Subscription-Userinfo"))
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))

	if resp.StatusCode == http.StatusNotModified {
		return FetchResult{
			ETag:        respETag,
			NotModified: true,
			StatusCode:  resp.StatusCode,
			Userinfo:    ui,
			ContentType: contentType,
			FetchedAt:   now,
		}, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FetchResult{
			StatusCode:  resp.StatusCode,
			ETag:        respETag,
			Userinfo:    ui,
			ContentType: contentType,
			FetchedAt:   now,
		}, fmt.Errorf("fetch subscription from %s returned HTTP %d", parsed.Host, resp.StatusCode)
	}

	body, err := netguard.ReadLimited(resp.Body, f.maxBodyBytes)
	if err != nil {
		return FetchResult{
			StatusCode:  resp.StatusCode,
			FetchedAt:   now,
		}, fmt.Errorf("read subscription body from %s: %s", parsed.Host, sanitizeFetchErr(rawURL, err))
	}

	return FetchResult{
		Body:        body,
		ETag:        respETag,
		NotModified: false,
		StatusCode:  resp.StatusCode,
		Userinfo:    ui,
		ContentType: contentType,
		FetchedAt:   now,
	}, nil
}
