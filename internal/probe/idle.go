package probe

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"starline/internal/logging"
	"starline/internal/redact"
	"starline/internal/store"
)

const (
	DefaultWaitSeconds = 75
	MinWaitSeconds     = 10
	MaxWaitSeconds     = 240
	DefaultTargetHost  = "www.gstatic.com"
)

var reHostname = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$`)

type ChainLookup func(host string) []string

// Phases records per-phase keep-alive probe timings in milliseconds / seconds.
// Nil indicates the phase was not measured.
// Note: ConnectMS is measured as TLSHandshakeStart - ConnectStart, which includes
// the HTTP CONNECT tunnel RTT against the local proxy (e.g., 127.0.0.1:7897).
// TCPDialMS is strictly the TCP dial RTT to the local proxy endpoint.
type Phases struct {
	TCPDialMS      *float64 `json:"tcp_dial_ms"`
	ConnectMS      *float64 `json:"connect_ms"`
	TLSMS          *float64 `json:"tls_ms"`
	FirstRespMS    *float64 `json:"first_resp_ms"`
	SilentTargetS  *int     `json:"silent_target_s"`
	SilentElapsedS *float64 `json:"silent_elapsed_s"`
}

func (ph Phases) marshal() string {
	b, err := json.Marshal(ph)
	if err != nil {
		return ""
	}
	return string(b)
}

func round1(ms float64) *float64 {
	if ms < 0 {
		return nil
	}
	v := math.Round(ms*10) / 10
	return &v
}

// Runner executes async read-only silent HTTPS keep-alive probes through the local HTTP proxy.
type Runner struct {
	proxyURL    *url.URL
	store       *store.Store
	chainLookup ChainLookup
	baseCtx     context.Context

	mu   sync.RWMutex
	logs *logging.Manager
}

func NewRunner(baseCtx context.Context, rawProxyURL string, st *store.Store, lookup ChainLookup) (*Runner, error) {
	u, err := url.Parse(rawProxyURL)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}
	return &Runner{
		proxyURL:    u,
		store:       st,
		chainLookup: lookup,
		baseCtx:     baseCtx,
	}, nil
}

// SetLogger attaches the unified structured logger (optional).
func (r *Runner) SetLogger(logs *logging.Manager) {
	r.mu.Lock()
	r.logs = logs
	r.mu.Unlock()
}

// SetProxyURL updates the local proxy URL used by subsequent probes.
// Invalid URLs or URLs missing scheme/host are ignored.
func (r *Runner) SetProxyURL(raw string) {
	if r == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return
	}
	r.mu.Lock()
	r.proxyURL = u
	r.mu.Unlock()
}

// ProxyURL returns the sanitized scheme://host proxy URL string without userinfo or query parameters.
func (r *Runner) ProxyURL() string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	pu := r.proxyURL
	r.mu.RUnlock()
	if pu == nil || pu.Scheme == "" || pu.Host == "" {
		return ""
	}
	u := url.URL{Scheme: pu.Scheme, Host: pu.Host}
	return u.String()
}

func (r *Runner) emitLog(level, msg string) {
	r.mu.RLock()
	logs := r.logs
	r.mu.RUnlock()
	if logs != nil {
		logs.Emit("probe", level, msg)
	}
}

// NormalizeParams validates and clamps idle probe parameters to prevent abuse/SSRF.
func NormalizeParams(waitSeconds int, targetHost string) (int, string, error) {
	if waitSeconds == 0 {
		waitSeconds = DefaultWaitSeconds
	}
	if waitSeconds < MinWaitSeconds {
		waitSeconds = MinWaitSeconds
	}
	if waitSeconds > MaxWaitSeconds {
		waitSeconds = MaxWaitSeconds
	}

	host := strings.ToLower(strings.TrimSpace(targetHost))
	if host == "" {
		host = DefaultTargetHost
	}
	if len(host) > 253 || !reHostname.MatchString(host) {
		return 0, "", errors.New("target_host must be a valid public DNS hostname")
	}
	if ip := net.ParseIP(host); ip != nil {
		return 0, "", errors.New("target_host must not be an IP literal")
	}
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return 0, "", errors.New("target_host must not be a local or internal domain")
	}
	return waitSeconds, host, nil
}

func (r *Runner) Start(ctx context.Context, waitSeconds int, targetHost string) (store.IdleProbe, error) {
	waitSeconds, host, err := NormalizeParams(waitSeconds, targetHost)
	if err != nil {
		return store.IdleProbe{}, err
	}

	targetS := waitSeconds
	initPhases := Phases{SilentTargetS: &targetS}
	now := time.Now().UTC()
	p := store.IdleProbe{
		StartedAt:   now,
		WaitSeconds: waitSeconds,
		TargetHost:  host,
		Status:      "running",
		ElapsedS:    0,
		Detail:      fmt.Sprintf("establishing keep-alive HTTPS connection to %s via proxy", host),
		PhasesJSON:  initPhases.marshal(),
	}
	id, err := r.store.CreateIdleProbe(ctx, p)
	if err != nil {
		return store.IdleProbe{}, err
	}
	p.ID = id
	r.emitLog("info", fmt.Sprintf("idle probe #%d started: host=%s wait=%ds", p.ID, p.TargetHost, p.WaitSeconds))

	go r.execute(p, initPhases)
	return p, nil
}

func (r *Runner) execute(p store.IdleProbe, phases Phases) {
	targetURL := probeURLForHost(p.TargetHost)
	method := http.MethodHead
	if strings.Contains(targetURL, "generate_204") {
		method = http.MethodGet
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var dialStart, dialDone time.Time
	var dialMu sync.Mutex

	r.mu.RLock()
	proxyURL := r.proxyURL
	r.mu.RUnlock()

	transport := &http.Transport{
		Proxy: http.ProxyURL(proxyURL),
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialMu.Lock()
			if dialStart.IsZero() {
				dialStart = time.Now()
			}
			dialMu.Unlock()
			conn, err := dialer.DialContext(ctx, network, addr)
			dialMu.Lock()
			if dialDone.IsZero() {
				dialDone = time.Now()
			}
			dialMu.Unlock()
			return conn, err
		},
		DisableKeepAlives:     false,
		MaxIdleConns:          2,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       time.Duration(p.WaitSeconds+60) * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		TLSClientConfig: &tls.Config{
			ServerName: p.TargetHost,
			MinVersion: tls.VersionTLS12,
		},
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   25 * time.Second,
	}

	// Step 1: Establish keep-alive connection and capture httptrace phase timings.
	t1 := time.Now()
	status1, _, _, tr1, err := doTraceRequest(r.baseCtx, client, method, targetURL)
	dialMu.Lock()
	ds, dd := dialStart, dialDone
	dialMu.Unlock()
	if !ds.IsZero() && !dd.IsZero() {
		phases.TCPDialMS = round1(dd.Sub(ds).Seconds() * 1000)
	}
	if !ds.IsZero() && !tr1.tlsStart.IsZero() {
		phases.ConnectMS = round1(tr1.tlsStart.Sub(ds).Seconds() * 1000)
	} else if !tr1.connectStart.IsZero() && !tr1.tlsStart.IsZero() {
		phases.ConnectMS = round1(tr1.tlsStart.Sub(tr1.connectStart).Seconds() * 1000)
	}
	if !tr1.tlsStart.IsZero() && !tr1.tlsDone.IsZero() {
		phases.TLSMS = round1(tr1.tlsDone.Sub(tr1.tlsStart).Seconds() * 1000)
	}
	if !tr1.firstResp.IsZero() {
		base := tr1.wroteRequest
		if base.IsZero() {
			base = tr1.tlsDone
		}
		if base.IsZero() {
			base = t1
		}
		phases.FirstRespMS = round1(tr1.firstResp.Sub(base).Seconds() * 1000)
	}
	p.PhasesJSON = phases.marshal()

	if err != nil {
		r.finish(p, "error", "", fmt.Sprintf("initial request failed: %s", redact.Text(err.Error())), phases)
		return
	}
	rtt1 := time.Since(t1).Milliseconds()

	// Capture live proxy chain from Mihomo /connections while socket is open.
	chainStr := ""
	if r.chainLookup != nil {
		if ch := r.chainLookup(p.TargetHost); len(ch) > 0 {
			chainStr = strings.Join(ch, " → ")
		}
	}
	p.ProxyChain = chainStr
	p.Detail = fmt.Sprintf("connected (HTTP %d, rtt=%dms), waiting silently %ds", status1, rtt1, p.WaitSeconds)
	_ = r.store.UpdateIdleProbe(r.baseCtx, p)

	// Step 2: Silent idle wait.
	waitStart := time.Now()
	timer := time.NewTimer(time.Duration(p.WaitSeconds) * time.Second)
	defer timer.Stop()
	select {
	case <-r.baseCtx.Done():
		phases.SilentElapsedS = round1(time.Since(waitStart).Seconds())
		r.finish(p, "error", chainStr, "probe cancelled by daemon shutdown", phases)
		return
	case <-timer.C:
	}
	phases.SilentElapsedS = round1(time.Since(waitStart).Seconds())

	// Step 3: Probe connection reuse on the exact same transport.
	t2 := time.Now()
	status2, reused, idleDur, _, err := doTraceRequest(r.baseCtx, client, method, targetURL)
	rtt2 := time.Since(t2).Milliseconds()
	if err != nil {
		r.finish(p, "dropped", chainStr, fmt.Sprintf("post-idle request failed after %ds: %s", p.WaitSeconds, redact.Text(err.Error())), phases)
		return
	}

	if reused {
		r.finish(p, "survived", chainStr, fmt.Sprintf("reused=true, idle=%.1fs, HTTP %d, rtt=%dms", idleDur.Seconds(), status2, rtt2), phases)
		return
	}
	r.finish(p, "dropped", chainStr, fmt.Sprintf("connection closed during %ds idle wait (reused=false), new conn HTTP %d, rtt=%dms", p.WaitSeconds, status2, rtt2), phases)
}

func (r *Runner) finish(p store.IdleProbe, status, chain, detail string, phases Phases) {
	now := time.Now().UTC()
	p.FinishedAt = now
	p.Status = status
	p.ProxyChain = chain
	p.ElapsedS = float64(int(now.Sub(p.StartedAt).Seconds()*10)) / 10
	p.Detail = redact.Text(detail)
	p.PhasesJSON = phases.marshal()
	_ = r.store.UpdateIdleProbe(context.Background(), p)

	lvl := "info"
	if status == "dropped" || status == "error" {
		lvl = "warn"
	}
	r.emitLog(lvl, fmt.Sprintf("idle probe #%d finished: status=%s host=%s elapsed=%.1fs detail=%s", p.ID, status, p.TargetHost, p.ElapsedS, p.Detail))
}

type traceTimes struct {
	connectStart time.Time
	connectDone  time.Time
	tlsStart     time.Time
	tlsDone      time.Time
	wroteRequest time.Time
	firstResp    time.Time
}

func doTraceRequest(ctx context.Context, client *http.Client, method, targetURL string) (int, bool, time.Duration, traceTimes, error) {
	var reused bool
	var idleTime time.Duration
	var tt traceTimes
	var mu sync.Mutex

	trace := &httptrace.ClientTrace{
		ConnectStart: func(_, _ string) {
			mu.Lock()
			if tt.connectStart.IsZero() {
				tt.connectStart = time.Now()
			}
			mu.Unlock()
		},
		ConnectDone: func(_, _ string, _ error) {
			mu.Lock()
			if tt.connectDone.IsZero() {
				tt.connectDone = time.Now()
			}
			mu.Unlock()
		},
		TLSHandshakeStart: func() {
			mu.Lock()
			if tt.tlsStart.IsZero() {
				tt.tlsStart = time.Now()
			}
			mu.Unlock()
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, _ error) {
			mu.Lock()
			if tt.tlsDone.IsZero() {
				tt.tlsDone = time.Now()
			}
			mu.Unlock()
		},
		WroteRequest: func(_ httptrace.WroteRequestInfo) {
			mu.Lock()
			if tt.wroteRequest.IsZero() {
				tt.wroteRequest = time.Now()
			}
			mu.Unlock()
		},
		GotFirstResponseByte: func() {
			mu.Lock()
			if tt.firstResp.IsZero() {
				tt.firstResp = time.Now()
			}
			mu.Unlock()
		},
		GotConn: func(info httptrace.GotConnInfo) {
			mu.Lock()
			reused = info.Reused
			if info.WasIdle {
				idleTime = info.IdleTime
			}
			mu.Unlock()
		},
	}

	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), method, targetURL, nil)
	if err != nil {
		return 0, false, 0, traceTimes{}, err
	}
	req.Header.Set("User-Agent", "starline-idle-probe/0.2")
	resp, err := client.Do(req)
	mu.Lock()
	snap := tt
	r := reused
	it := idleTime
	mu.Unlock()
	if err != nil {
		return 0, r, it, snap, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode, r, it, snap, nil
}

// ComputePhases builds a Phases struct from captured trace timestamps (exported for unit tests).
func ComputePhases(dialStart, dialDone, tlsStart, tlsDone, wroteReq, firstResp time.Time, silentTargetS int, silentElapsedS float64) Phases {
	ts := silentTargetS
	ph := Phases{SilentTargetS: &ts}
	if !dialStart.IsZero() && !dialDone.IsZero() {
		ph.TCPDialMS = round1(dialDone.Sub(dialStart).Seconds() * 1000)
	}
	if !dialStart.IsZero() && !tlsStart.IsZero() {
		ph.ConnectMS = round1(tlsStart.Sub(dialStart).Seconds() * 1000)
	}
	if !tlsStart.IsZero() && !tlsDone.IsZero() {
		ph.TLSMS = round1(tlsDone.Sub(tlsStart).Seconds() * 1000)
	}
	if !firstResp.IsZero() {
		base := wroteReq
		if base.IsZero() {
			base = tlsDone
		}
		if !base.IsZero() {
			ph.FirstRespMS = round1(firstResp.Sub(base).Seconds() * 1000)
		}
	}
	if silentElapsedS > 0 {
		se := math.Round(silentElapsedS*10) / 10
		ph.SilentElapsedS = &se
	}
	return ph
}

func probeURLForHost(host string) string {
	switch host {
	case "www.gstatic.com", "connectivitycheck.gstatic.com", "clients3.google.com":
		return "https://" + host + "/generate_204"
	default:
		return "https://" + host + "/"
	}
}
