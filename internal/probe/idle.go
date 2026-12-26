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
	DefaultWaitSeconds  = 75
	MinWaitSeconds      = 10
	MaxWaitSeconds      = 240
	DefaultTargetHost   = "www.gstatic.com"
	MaxConcurrentProbes = 4
)

var (
	// ErrTooManyProbes is returned when MaxConcurrentProbes probes are already running.
	ErrTooManyProbes = errors.New("maximum concurrent idle probes reached")
	// ErrRunnerStopped is returned when Start is called after Stop.
	ErrRunnerStopped = errors.New("probe runner is stopping")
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
	runCtx      context.Context
	runCancel   context.CancelFunc

	sem    chan struct{}
	wg     sync.WaitGroup
	execMu sync.Mutex
	active map[int64]context.CancelFunc
	closed bool

	mu            sync.RWMutex
	logs          *logging.Manager
	dialTargetURL func(host string) string // nil uses probeURLForHost (test hook)
}

func NewRunner(baseCtx context.Context, rawProxyURL string, st *store.Store, lookup ChainLookup) (*Runner, error) {
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	u, err := url.Parse(rawProxyURL)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}
	runCtx, runCancel := context.WithCancel(baseCtx)
	return &Runner{
		proxyURL:    u,
		store:       st,
		chainLookup: lookup,
		baseCtx:     baseCtx,
		runCtx:      runCtx,
		runCancel:   runCancel,
		sem:         make(chan struct{}, MaxConcurrentProbes),
		active:      make(map[int64]context.CancelFunc),
	}, nil
}

// Running reports whether an idle probe is in flight without fetching probe history.
func (r *Runner) Running() bool {
	if r == nil {
		return false
	}
	r.execMu.Lock()
	defer r.execMu.Unlock()
	return len(r.active) != 0
}

// Cancel cancels an in-flight probe by ID. Returns true if the probe was active.
func (r *Runner) Cancel(id int64) bool {
	if r == nil {
		return false
	}
	r.execMu.Lock()
	cancel, ok := r.active[id]
	r.execMu.Unlock()
	if ok && cancel != nil {
		cancel()
		return true
	}
	return false
}

// Stop cancels all active probes and waits until every probe has persisted its
// terminal state to SQLite. Safe to call multiple times.
func (r *Runner) Stop() {
	if r == nil {
		return
	}
	r.execMu.Lock()
	if !r.closed {
		r.closed = true
		if r.runCancel != nil {
			r.runCancel()
		}
		for _, cancel := range r.active {
			if cancel != nil {
				cancel()
			}
		}
	}
	r.execMu.Unlock()
	r.wg.Wait()
}

func (r *Runner) isClosed() bool {
	r.execMu.Lock()
	closed := r.closed
	r.execMu.Unlock()
	return closed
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
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".home.arpa") {
		return 0, "", errors.New("target_host must not be a local or internal domain")
	}
	return waitSeconds, host, nil
}

func (r *Runner) Start(ctx context.Context, waitSeconds int, targetHost string) (store.IdleProbe, error) {
	waitSeconds, host, err := NormalizeParams(waitSeconds, targetHost)
	if err != nil {
		return store.IdleProbe{}, err
	}

	if r.isClosed() {
		return store.IdleProbe{}, ErrRunnerStopped
	}
	select {
	case r.sem <- struct{}{}:
	default:
		return store.IdleProbe{}, ErrTooManyProbes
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
		<-r.sem
		return store.IdleProbe{}, err
	}
	p.ID = id

	r.execMu.Lock()
	if r.closed {
		r.execMu.Unlock()
		<-r.sem
		p.FinishedAt = time.Now().UTC()
		p.Status = "error"
		p.Detail = "probe cancelled by daemon shutdown"
		if err := r.store.UpdateIdleProbe(context.Background(), p); err != nil {
			r.emitLog("warn", fmt.Sprintf("idle probe #%d shutdown update failed: %s", p.ID, redact.Text(err.Error())))
		}
		return store.IdleProbe{}, ErrRunnerStopped
	}
	pctx, pcancel := context.WithCancel(r.runCtx)
	r.active[p.ID] = pcancel
	r.wg.Add(1)
	r.execMu.Unlock()

	r.emitLog("info", fmt.Sprintf("idle probe #%d started: host=%s wait=%ds", p.ID, p.TargetHost, p.WaitSeconds))

	go func() {
		defer func() {
			r.execMu.Lock()
			cancel := r.active[p.ID]
			delete(r.active, p.ID)
			r.execMu.Unlock()
			if cancel != nil {
				cancel()
			}
			<-r.sem
			r.wg.Done()
		}()
		r.execute(pctx, p, initPhases)
	}()
	return p, nil
}

func (r *Runner) execute(pctx context.Context, p store.IdleProbe, phases Phases) {
	r.mu.RLock()
	proxyURL := r.proxyURL
	urlFn := r.dialTargetURL
	r.mu.RUnlock()

	var targetURL string
	if urlFn != nil {
		targetURL = urlFn(p.TargetHost)
	} else {
		targetURL = probeURLForHost(p.TargetHost)
	}
	method := http.MethodHead
	if strings.Contains(targetURL, "generate_204") {
		method = http.MethodGet
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var dialStart, dialDone time.Time
	var dialMu sync.Mutex

	// ForceAttemptHTTP2 is intentionally left false (HTTP/1.1 default) because
	// idle keep-alive probes specifically measure per-connection reuse across
	// local HTTP CONNECT tunnels without changing framing semantics to H2 mux.
	transport := &http.Transport{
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
	if proxyURL != nil && proxyURL.Scheme != "" && proxyURL.Host != "" {
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Step 1: Establish keep-alive connection and capture httptrace phase timings.
	t1 := time.Now()
	res1, err := doTraceRequest(pctx, client, method, targetURL)
	dialMu.Lock()
	ds, dd := dialStart, dialDone
	dialMu.Unlock()
	if !ds.IsZero() && !dd.IsZero() {
		phases.TCPDialMS = round1(dd.Sub(ds).Seconds() * 1000)
	}
	if !ds.IsZero() && !res1.trace.tlsStart.IsZero() {
		phases.ConnectMS = round1(res1.trace.tlsStart.Sub(ds).Seconds() * 1000)
	} else if !res1.trace.connectStart.IsZero() && !res1.trace.tlsStart.IsZero() {
		phases.ConnectMS = round1(res1.trace.tlsStart.Sub(res1.trace.connectStart).Seconds() * 1000)
	}
	if !res1.trace.tlsStart.IsZero() && !res1.trace.tlsDone.IsZero() {
		phases.TLSMS = round1(res1.trace.tlsDone.Sub(res1.trace.tlsStart).Seconds() * 1000)
	}
	if !res1.trace.firstResp.IsZero() {
		base := res1.trace.wroteRequest
		if base.IsZero() {
			base = res1.trace.tlsDone
		}
		if base.IsZero() {
			base = t1
		}
		phases.FirstRespMS = round1(res1.trace.firstResp.Sub(base).Seconds() * 1000)
	}
	p.PhasesJSON = phases.marshal()

	if err != nil {
		if pctx.Err() != nil {
			r.finish(p, "error", "", r.cancelDetail(), phases)
			return
		}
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

	// Short-circuit immediately if the origin sent Connection: close; waiting
	// for the silent window would waste time and misreport a dropped tunnel.
	if res1.respClose {
		r.finish(p, "error", chainStr, fmt.Sprintf("server sent Connection: close on initial request (HTTP %d, proto=%s, rtt=%dms); keep-alive probe skipped", res1.status, res1.proto, rtt1), phases)
		return
	}

	p.Detail = fmt.Sprintf("connected (HTTP %d, rtt=%dms), waiting silently %ds", res1.status, rtt1, p.WaitSeconds)
	if err := r.store.UpdateIdleProbe(pctx, p); err != nil && pctx.Err() == nil {
		r.emitLog("warn", fmt.Sprintf("idle probe #%d progress update failed: %s", p.ID, redact.Text(err.Error())))
	}

	// Step 2: Silent idle wait.
	waitStart := time.Now()
	timer := time.NewTimer(time.Duration(p.WaitSeconds) * time.Second)
	defer timer.Stop()
	select {
	case <-pctx.Done():
		phases.SilentElapsedS = round1(time.Since(waitStart).Seconds())
		r.finish(p, "error", chainStr, r.cancelDetail(), phases)
		return
	case <-timer.C:
	}
	phases.SilentElapsedS = round1(time.Since(waitStart).Seconds())

	// Step 3: Probe connection reuse on the exact same transport.
	t2 := time.Now()
	res2, err := doTraceRequest(pctx, client, method, targetURL)
	rtt2 := time.Since(t2).Milliseconds()
	if err != nil {
		if pctx.Err() != nil {
			r.finish(p, "error", chainStr, r.cancelDetail(), phases)
			return
		}
		r.finish(p, "dropped", chainStr, fmt.Sprintf("post-idle request failed after %ds: %s", p.WaitSeconds, redact.Text(err.Error())), phases)
		return
	}

	if res2.reused {
		r.finish(p, "survived", chainStr, fmt.Sprintf("reused=true, idle=%.1fs, HTTP %d, rtt=%dms", res2.idleTime.Seconds(), res2.status, rtt2), phases)
		return
	}
	r.finish(p, "dropped", chainStr, fmt.Sprintf("connection closed during %ds idle wait (reused=false), new conn HTTP %d, rtt=%dms", p.WaitSeconds, res2.status, rtt2), phases)
}

func (r *Runner) cancelDetail() string {
	if r.isClosed() || r.baseCtx.Err() != nil {
		return "probe cancelled by daemon shutdown"
	}
	return "probe cancelled"
}

func (r *Runner) finish(p store.IdleProbe, status, chain, detail string, phases Phases) {
	now := time.Now().UTC()
	p.FinishedAt = now
	p.Status = status
	p.ProxyChain = chain
	p.ElapsedS = float64(int(now.Sub(p.StartedAt).Seconds()*10)) / 10
	p.Detail = redact.Text(detail)
	p.PhasesJSON = phases.marshal()
	if err := r.store.UpdateIdleProbe(context.Background(), p); err != nil {
		r.emitLog("warn", fmt.Sprintf("idle probe #%d final update failed: %s", p.ID, redact.Text(err.Error())))
	}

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

type traceResult struct {
	status    int
	reused    bool
	idleTime  time.Duration
	respClose bool
	proto     string
	trace     traceTimes
}

func doTraceRequest(ctx context.Context, client *http.Client, method, targetURL string) (traceResult, error) {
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
		return traceResult{}, err
	}
	req.Header.Set("User-Agent", "starline-idle-probe/0.2")
	resp, err := client.Do(req)
	mu.Lock()
	snap := tt
	r := reused
	it := idleTime
	mu.Unlock()
	if err != nil {
		return traceResult{reused: r, idleTime: it, trace: snap}, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return traceResult{
		status:    resp.StatusCode,
		reused:    r,
		idleTime:  it,
		respClose: resp.Close,
		proto:     resp.Proto,
		trace:     snap,
	}, nil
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
