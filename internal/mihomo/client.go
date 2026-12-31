package mihomo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"starline/internal/redact"
)

const (
	maxMihomoResponseBytes = 32 << 20 // 32 MiB
	maxDrainBytes          = 4096
	maxDelayTimeoutMs      = 30000
	defaultStreamOpTimeout = 60 * time.Second
)

// Client talks directly to the local Mihomo external controller API.
type Client struct {
	baseURL string
	secret  string
	http    *http.Client
	stream  *http.Client
}

func newLocalTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // Always talk directly to local controller.
	tr.DialContext = (&net.Dialer{
		Timeout:   2 * time.Second,
		KeepAlive: 15 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 5 * time.Second
	tr.ExpectContinueTimeout = 1 * time.Second
	tr.MaxIdleConns = 16
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 30 * time.Second
	return tr
}

func NewClient(baseURL, secret string) *Client {
	transport := newLocalTransport()
	streamTransport := transport.Clone()
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		secret:  secret,
		http: &http.Client{
			Timeout:   5 * time.Second,
			Transport: transport,
		},
		stream: &http.Client{
			Transport: streamTransport, // No fixed timeout; controlled strictly by request ctx.
		},
	}
}

// CloseIdleConnections closes idle connections on both the control and stream HTTP clients.
func (c *Client) CloseIdleConnections() {
	if c == nil {
		return
	}
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
	if c.stream != nil {
		c.stream.CloseIdleConnections()
	}
}

type VersionResponse struct {
	Meta    bool   `json:"meta"`
	Version string `json:"version"`
}

type ConnectionsSnapshot struct {
	HasTotals     bool         `json:"-"`
	DownloadTotal int64        `json:"downloadTotal"`
	UploadTotal   int64        `json:"uploadTotal"`
	Connections   []Connection `json:"connections"`
	Memory        int64        `json:"memory"`
}

type Connection struct {
	ID       string   `json:"id"`
	Metadata Metadata `json:"metadata"`
	Upload   int64    `json:"upload"`
	Download int64    `json:"download"`
	Start    string   `json:"start"`
	Chains   []string `json:"chains"`
	Rule     string   `json:"rule"`
	Payload  string   `json:"rulePayload"`
}

type Metadata struct {
	Network         string `json:"network"`
	Type            string `json:"type"`
	SourceIP        string `json:"sourceIP,omitempty"`
	SourcePort      string `json:"sourcePort,omitempty"`
	DestinationIP   string `json:"destinationIP"`
	DestinationPort string `json:"destinationPort"`
	Host            string `json:"host"`
	SniffHost       string `json:"sniffHost"`
	Process         string `json:"process"`
	ProcessPath     string `json:"processPath,omitempty"`
}

type ProxiesResponse struct {
	Proxies map[string]ProxyInfo `json:"proxies"`
}

type ProxyExtra struct {
	Alive   bool           `json:"alive"`
	History []DelayHistory `json:"history"`
}

type ProxyInfo struct {
	Name         string                `json:"name"`
	Type         string                `json:"type"`
	Now          string                `json:"now"`
	All          []string              `json:"all"`
	Alive        bool                  `json:"alive"`
	History      []DelayHistory        `json:"history"`
	DialerProxy  string                `json:"dialer-proxy,omitempty"`
	Fixed        string                `json:"fixed,omitempty"`
	Hidden       bool                  `json:"hidden,omitempty"`
	ProviderName string                `json:"provider-name,omitempty"`
	TestURL      string                `json:"testUrl,omitempty"`
	Extra        map[string]ProxyExtra `json:"extra,omitempty"`
}

type DelayHistory struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
}

type RuleExtra struct {
	Disabled  bool   `json:"disabled,omitempty"`
	HitCount  int64  `json:"hitCount,omitempty"`
	HitAt     string `json:"hitAt,omitempty"`
	MissCount int64  `json:"missCount,omitempty"`
	MissAt    string `json:"missAt,omitempty"`
}

type Rule struct {
	Type    string     `json:"type"`
	Payload string     `json:"payload"`
	Proxy   string     `json:"proxy"`
	Size    int        `json:"size,omitempty"`
	Extra   *RuleExtra `json:"extra,omitempty"`
}

type RulesResponse struct {
	Rules []Rule `json:"rules"`
}

type RuleProvider struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Behavior    string `json:"behavior"`
	VehicleType string `json:"vehicleType"`
	RuleCount   int    `json:"ruleCount"`
	UpdatedAt   string `json:"updatedAt"`
	Format      string `json:"format,omitempty"`
}

type ProxyProvider struct {
	Name        string      `json:"name"`
	Type        string      `json:"type"`
	VehicleType string      `json:"vehicleType"`
	Proxies     []ProxyInfo `json:"proxies,omitempty"`
	UpdatedAt   string      `json:"updatedAt,omitempty"`
	TestURL     string      `json:"testUrl,omitempty"`
}

type ProxyProvidersResponse struct {
	Providers map[string]ProxyProvider `json:"providers"`
}

type RuleProvidersResponse struct {
	Providers map[string]RuleProvider `json:"providers"`
}

// RuntimeConfigs is a strict whitelist of non-sensitive fields from GET /configs.
// It deliberately omits authentication, lan-allowed-ips, ss/tuic/vmess secrets, and geox URLs.
type RuntimeConfigs struct {
	Port              int    `json:"port"`
	SocksPort         int    `json:"socks-port"`
	RedirPort         int    `json:"redir-port"`
	TProxyPort        int    `json:"tproxy-port"`
	MixedPort         int    `json:"mixed-port"`
	AllowLAN          bool   `json:"allow-lan"`
	BindAddress       string `json:"bind-address"`
	Mode              string `json:"mode"`
	LogLevel          string `json:"log-level"`
	IPv6              bool   `json:"ipv6"`
	FindProcessMode   string `json:"find-process-mode"`
	UnifiedDelay      bool   `json:"unified-delay"`
	TCPConcurrent     bool   `json:"tcp-concurrent"`
	KeepAliveIdle     int    `json:"keep-alive-idle"`
	KeepAliveInterval int    `json:"keep-alive-interval"`
	Sniffing          bool   `json:"sniffing"`
	TUNEnabled        bool   `json:"tun_enabled"`
}

type LogLine struct {
	Type    string `json:"type"`
	Payload string `json:"payload"`
}

func (c *Client) setAuth(req *http.Request) {
	if c.secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
}

// APIError represents an error communicating with the Mihomo controller API.
// Message is always redacted; Unwrap exposes only safe context sentinels so
// errors.Is works without leaking unredacted underlying error text.
type APIError struct {
	Method     string
	Path       string
	StatusCode int // 0 for transport, stream, or decode failures
	Message    string
	cause      error
}

func (e *APIError) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("mihomo %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("mihomo %s %s failed: %s", e.Method, e.Path, e.Message)
}

func (e *APIError) Unwrap() error {
	return e.cause
}

func safeContextCause(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func withFallbackDeadline(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func (c *Client) doRequest(ctx context.Context, client *http.Client, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	c.setAuth(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		cause := safeContextCause(err)
		if cause == nil {
			cause = safeContextCause(ctx.Err())
		}
		return &APIError{
			Method:  method,
			Path:    redact.Text(path),
			Message: redact.Text(err.Error()),
			cause:   cause,
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &APIError{
			Method:     method,
			Path:       redact.Text(path),
			StatusCode: resp.StatusCode,
			Message:    redact.SanitizeLogLine(string(raw)),
		}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))
		return nil
	}
	limited := &io.LimitedReader{R: resp.Body, N: maxMihomoResponseBytes + 1}
	err = json.NewDecoder(limited).Decode(out)
	if limited.N == 0 {
		return fmt.Errorf("mihomo %s %s response exceeded %d bytes", method, redact.Text(path), maxMihomoResponseBytes)
	}
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))
	return nil
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	return c.doRequest(ctx, c.http, http.MethodGet, path, nil, out)
}

func (c *Client) Version(ctx context.Context) (VersionResponse, error) {
	var v VersionResponse
	err := c.getJSON(ctx, "/version", &v)
	return v, err
}

func (c *Client) Connections(ctx context.Context) (ConnectionsSnapshot, error) {
	// Missing/null counters are not an explicit kernel reset to zero.
	snap := ConnectionsSnapshot{UploadTotal: -1, DownloadTotal: -1}
	err := c.getJSON(ctx, "/connections", &snap)
	snap.HasTotals = err == nil && snap.UploadTotal >= 0 && snap.DownloadTotal >= 0
	if !snap.HasTotals {
		snap.UploadTotal, snap.DownloadTotal = 0, 0
	}
	if snap.Connections == nil {
		snap.Connections = []Connection{}
	}
	return snap, err
}

func (c *Client) Proxies(ctx context.Context) (map[string]ProxyInfo, error) {
	var resp ProxiesResponse
	if err := c.getJSON(ctx, "/proxies", &resp); err != nil {
		return nil, err
	}
	if resp.Proxies == nil {
		return map[string]ProxyInfo{}, nil
	}
	return resp.Proxies, nil
}

// SwitchProxy selects target inside a Selector/Fallback/URLTest policy group.
func (c *Client) SwitchProxy(ctx context.Context, group, target string) error {
	path := "/proxies/" + url.PathEscape(group)
	return c.doRequest(ctx, c.http, http.MethodPut, path, map[string]string{"name": target}, nil)
}

// UnpinProxy clears a Fallback/URLTest group's `fixed` lock via DELETE /proxies/{group}.
func (c *Client) UnpinProxy(ctx context.Context, group string) error {
	path := "/proxies/" + url.PathEscape(group)
	return c.doRequest(ctx, c.http, http.MethodDelete, path, nil, nil)
}

// GetProxyDelay triggers a latency test against testURL via GET /proxies/{name}/delay.
func (c *Client) GetProxyDelay(ctx context.Context, name, testURL string, timeoutMs int) (int, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	} else if timeoutMs > maxDelayTimeoutMs {
		timeoutMs = maxDelayTimeoutMs
	}
	q := url.Values{}
	if testURL != "" {
		q.Set("url", testURL)
	}
	q.Set("timeout", strconv.Itoa(timeoutMs))
	path := "/proxies/" + url.PathEscape(name) + "/delay?" + q.Encode()

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs+2000)*time.Millisecond)
	defer cancel()

	var resp struct {
		Delay int `json:"delay"`
	}
	if err := c.doRequest(callCtx, c.stream, http.MethodGet, path, nil, &resp); err != nil {
		return 0, err
	}
	return resp.Delay, nil
}

// CloseConnection terminates an active Mihomo connection by ID.
func (c *Client) CloseConnection(ctx context.Context, id string) error {
	path := "/connections/" + url.PathEscape(id)
	return c.doRequest(ctx, c.http, http.MethodDelete, path, nil, nil)
}

// CloseAllConnections terminates all active Mihomo connections via DELETE /connections.
func (c *Client) CloseAllConnections(ctx context.Context) error {
	return c.doRequest(ctx, c.http, http.MethodDelete, "/connections", nil, nil)
}

// FlushFakeIPCache clears Mihomo's fake-ip pool via POST /cache/fakeip/flush.
func (c *Client) FlushFakeIPCache(ctx context.Context) error {
	return c.doRequest(ctx, c.http, http.MethodPost, "/cache/fakeip/flush", nil, nil)
}

// FlushDNSCache clears Mihomo's DNS cache via POST /cache/dns/flush.
func (c *Client) FlushDNSCache(ctx context.Context) error {
	return c.doRequest(ctx, c.http, http.MethodPost, "/cache/dns/flush", nil, nil)
}

// UpdateRuleProvider triggers a remote refresh of a single rule-provider via PUT /providers/rules/{name}.
func (c *Client) UpdateRuleProvider(ctx context.Context, name string) error {
	path := "/providers/rules/" + url.PathEscape(name)
	callCtx, cancel := withFallbackDeadline(ctx, defaultStreamOpTimeout)
	defer cancel()
	return c.doRequest(callCtx, c.stream, http.MethodPut, path, nil, nil)
}

// GetProxyProviders retrieves proxy-provider metadata from GET /providers/proxies.
func (c *Client) GetProxyProviders(ctx context.Context) (map[string]ProxyProvider, error) {
	var resp ProxyProvidersResponse
	if err := c.getJSON(ctx, "/providers/proxies", &resp); err != nil {
		return nil, err
	}
	if resp.Providers == nil {
		return map[string]ProxyProvider{}, nil
	}
	return resp.Providers, nil
}

// UpdateProxyProvider triggers a remote refresh of a single proxy-provider via PUT /providers/proxies/{name}.
func (c *Client) UpdateProxyProvider(ctx context.Context, name string) error {
	path := "/providers/proxies/" + url.PathEscape(name)
	callCtx, cancel := withFallbackDeadline(ctx, defaultStreamOpTimeout)
	defer cancel()
	return c.doRequest(callCtx, c.stream, http.MethodPut, path, nil, nil)
}

// UpgradeGeo asks Mihomo to refresh its GeoIP/GeoSite databases via POST /upgrade/geo.
func (c *Client) UpgradeGeo(ctx context.Context) error {
	callCtx, cancel := withFallbackDeadline(ctx, defaultStreamOpTimeout)
	defer cancel()
	return c.doRequest(callCtx, c.stream, http.MethodPost, "/upgrade/geo", nil, nil)
}

// Restart asks Mihomo to perform a self-restart via POST /restart.
func (c *Client) Restart(ctx context.Context) error {
	return c.doRequest(ctx, c.http, http.MethodPost, "/restart", nil, nil)
}

// GetRules retrieves the live rule list from GET /rules.
func (c *Client) GetRules(ctx context.Context) ([]Rule, error) {
	var resp RulesResponse
	if err := c.getJSON(ctx, "/rules", &resp); err != nil {
		return nil, err
	}
	if resp.Rules == nil {
		return []Rule{}, nil
	}
	return resp.Rules, nil
}

// GetRuleProviders retrieves rule-provider metadata from GET /providers/rules.
func (c *Client) GetRuleProviders(ctx context.Context) (map[string]RuleProvider, error) {
	var resp RuleProvidersResponse
	if err := c.getJSON(ctx, "/providers/rules", &resp); err != nil {
		return nil, err
	}
	if resp.Providers == nil {
		return map[string]RuleProvider{}, nil
	}
	return resp.Providers, nil
}

// ReadTUN requires an explicit controller value. A missing field is not proof
// that the virtual interface was disabled.
func (c *Client) ReadTUN(ctx context.Context) (bool, error) {
	var raw struct {
		TUN struct {
			Enable *bool `json:"enable"`
		} `json:"tun"`
	}
	if err := c.getJSON(ctx, "/configs", &raw); err != nil {
		return false, err
	}
	if raw.TUN.Enable == nil {
		return false, errors.New("controller did not report tun.enable")
	}
	return *raw.TUN.Enable, nil
}

// GetConfigs retrieves the whitelisted non-sensitive runtime configuration from GET /configs.
func (c *Client) GetConfigs(ctx context.Context) (RuntimeConfigs, error) {
	var raw struct {
		Port              int    `json:"port"`
		SocksPort         int    `json:"socks-port"`
		RedirPort         int    `json:"redir-port"`
		TProxyPort        int    `json:"tproxy-port"`
		MixedPort         int    `json:"mixed-port"`
		AllowLAN          bool   `json:"allow-lan"`
		BindAddress       string `json:"bind-address"`
		Mode              string `json:"mode"`
		LogLevel          string `json:"log-level"`
		IPv6              bool   `json:"ipv6"`
		FindProcessMode   string `json:"find-process-mode"`
		UnifiedDelay      bool   `json:"unified-delay"`
		TCPConcurrent     bool   `json:"tcp-concurrent"`
		KeepAliveIdle     int    `json:"keep-alive-idle"`
		KeepAliveInterval int    `json:"keep-alive-interval"`
		Sniffing          bool   `json:"sniffing"`
		TUN               struct {
			Enable bool `json:"enable"`
		} `json:"tun"`
	}
	if err := c.getJSON(ctx, "/configs", &raw); err != nil {
		return RuntimeConfigs{}, err
	}
	return RuntimeConfigs{
		Port:              raw.Port,
		SocksPort:         raw.SocksPort,
		RedirPort:         raw.RedirPort,
		TProxyPort:        raw.TProxyPort,
		MixedPort:         raw.MixedPort,
		AllowLAN:          raw.AllowLAN,
		BindAddress:       raw.BindAddress,
		Mode:              raw.Mode,
		LogLevel:          raw.LogLevel,
		IPv6:              raw.IPv6,
		FindProcessMode:   raw.FindProcessMode,
		UnifiedDelay:      raw.UnifiedDelay,
		TCPConcurrent:     raw.TCPConcurrent,
		KeepAliveIdle:     raw.KeepAliveIdle,
		KeepAliveInterval: raw.KeepAliveInterval,
		Sniffing:          raw.Sniffing,
		TUNEnabled:        raw.TUN.Enable,
	}, nil
}

// PatchMode updates Mihomo's routing mode (rule|global|direct).
func (c *Client) PatchMode(ctx context.Context, mode string) error {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "rule", "global", "direct":
	default:
		return fmt.Errorf("invalid mihomo mode: %q (must be rule, global, or direct)", mode)
	}
	return c.doRequest(ctx, c.http, http.MethodPatch, "/configs", map[string]string{"mode": m}, nil)
}

// PatchLogLevel updates Mihomo's runtime log level (silent|error|warning|info|debug).
func (c *Client) PatchLogLevel(ctx context.Context, level string) error {
	lvl := strings.ToLower(strings.TrimSpace(level))
	if lvl == "warn" {
		lvl = "warning"
	}
	switch lvl {
	case "silent", "error", "warning", "info", "debug":
	default:
		return fmt.Errorf("invalid mihomo log level: %q", level)
	}
	return c.doRequest(ctx, c.http, http.MethodPatch, "/configs", map[string]string{"log-level": lvl}, nil)
}

// ReloadConfig triggers a full configuration reload via PUT /configs?force=true.
func (c *Client) ReloadConfig(ctx context.Context, path string) error {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return fmt.Errorf("mihomo reload config path cannot be empty")
	}
	callCtx, cancel := withFallbackDeadline(ctx, 15*time.Second)
	defer cancel()
	return c.doRequest(callCtx, c.stream, http.MethodPut, "/configs?force=true", map[string]string{"path": clean}, nil)
}

// PatchTUN toggles Mihomo's runtime TUN enable flag via PATCH /configs.
func (c *Client) PatchTUN(ctx context.Context, enabled bool) error {
	return c.doRequest(ctx, c.http, http.MethodPatch, "/configs", map[string]any{
		"tun": map[string]bool{"enable": enabled},
	}, nil)
}

// PatchMixedPort updates Mihomo's runtime mixed-port via PATCH /configs.
func (c *Client) PatchMixedPort(ctx context.Context, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid mixed-port: %d (must be 1..65535)", port)
	}
	return c.doRequest(ctx, c.http, http.MethodPatch, "/configs", map[string]int{"mixed-port": port}, nil)
}

// StreamLogs connects to GET /logs?level=<level> and invokes onLine for every JSON entry
// until ctx is cancelled or the server closes the stream.
func (c *Client) StreamLogs(ctx context.Context, level string, onLine func(LogLine)) error {
	lvl := strings.ToLower(strings.TrimSpace(level))
	if lvl == "" {
		lvl = "info"
	}
	if lvl == "warn" {
		lvl = "warning"
	}
	switch lvl {
	case "silent", "error", "warning", "info", "debug":
	default:
		return fmt.Errorf("invalid mihomo log level: %q", level)
	}

	path := "/logs?level=" + url.QueryEscape(lvl)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	c.setAuth(req)
	resp, err := c.stream.Do(req)
	if err != nil {
		cause := safeContextCause(err)
		if cause == nil {
			cause = safeContextCause(ctx.Err())
		}
		return &APIError{
			Method:  http.MethodGet,
			Path:    "/logs",
			Message: redact.Text(err.Error()),
			cause:   cause,
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return &APIError{
			Method:     http.MethodGet,
			Path:       "/logs",
			StatusCode: resp.StatusCode,
			Message:    redact.SanitizeLogLine(string(raw)),
		}
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry LogLine
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}
		if onLine != nil {
			onLine(entry)
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return &APIError{
			Method:  http.MethodGet,
			Path:    "/logs",
			Message: redact.Text(err.Error()),
			cause:   safeContextCause(err),
		}
	}
	return ctx.Err()
}

// IsGroupType returns true if a Mihomo proxy type represents a policy group.
func IsGroupType(t string) bool {
	switch t {
	case "Selector", "URLTest", "Fallback", "LoadBalance":
		return true
	default:
		return false
	}
}

// ResolveChain follows `now` links starting from groupName while preventing cycles.
func ResolveChain(proxies map[string]ProxyInfo, groupName string) []string {
	chain := make([]string, 0, 4)
	seen := make(map[string]struct{}, 6)
	cur := groupName
	for cur != "" {
		if _, dup := seen[cur]; dup {
			break
		}
		seen[cur] = struct{}{}
		chain = append(chain, cur)
		info, ok := proxies[cur]
		if !ok || info.Now == "" {
			break
		}
		cur = info.Now
	}
	return chain
}

// EffectiveHistory returns the node's own delay history, or follows `now` links
// until a target node with history entries is found.
func EffectiveHistory(proxies map[string]ProxyInfo, name string) []DelayHistory {
	seen := make(map[string]struct{}, 6)
	cur := name
	for cur != "" {
		if _, dup := seen[cur]; dup {
			break
		}
		seen[cur] = struct{}{}
		info, ok := proxies[cur]
		if !ok {
			break
		}
		if len(info.History) > 0 {
			return info.History
		}
		cur = info.Now
	}
	return nil
}
