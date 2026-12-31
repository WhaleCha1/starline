package collector

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/store"
	"starline/internal/website"
)

type ActiveConnection struct {
	ID          string
	Host        string
	DstIP       string
	DstPort     string
	Network     string
	Process     string
	Rule        string
	RulePayload string
	Chain       []string
	OpenTS      time.Time
	DurationMS  int64
	IdleMS      int64
	UpBytes     int64
	DownBytes   int64
	IsAIHost    bool
	IsTransport bool
}

type trackedConn struct {
	id           string
	host         string
	dstIP        string
	dstPort      string
	network      string
	process      string
	rule         string
	rulePayload  string
	chain        []string
	openTS       time.Time
	lastActiveTS time.Time
	upBytes      int64
	downBytes    int64
	isAIHost     bool
	isTransport  bool
	seen         bool // Scoped to one snapshot under ConnTracker.mu.
}

const (
	sessionQueueCap         = 64
	sessionDrainTimeout     = 2 * time.Second
	sessionDropWarnInterval = 10 * time.Second
)

// ConnTracker polls Mihomo /connections every interval, tracks idle time per connection,
// and flushes closed connections to SQLite immediately on disappearance.
type ConnTracker struct {
	client   *mihomo.Client
	store    *store.Store
	interval time.Duration
	logs     *logging.Manager

	writerMu       sync.RWMutex
	sessionCh      chan []store.ConnSession
	sessionWG      sync.WaitGroup
	droppedBatches atomic.Int64
	droppedRows    atomic.Int64
	lastDropWarnAt atomic.Int64

	pollMu            sync.Mutex // serializes tick() across Run() and concurrent PollOnce()
	flushMu           sync.Mutex
	mu                sync.RWMutex
	clientEpoch       uint64 // guarded by mu; bumped whenever client changes or clears
	active            map[string]*trackedConn
	ring              *activityStore
	lastFlushAt       time.Time
	connected         bool
	hasTotals         bool
	counters          KernelCounters
	lastUploadTotal   int64
	lastDownloadTotal int64
	lastTotalsAt      time.Time
	currentUpBps      int64
	currentDownBps    int64
	lastPollAt        time.Time
	lastError         string
	mihomoVersion     string
	mihomoVersionMu   sync.RWMutex
}

func NewConnTracker(client *mihomo.Client, st *store.Store, interval time.Duration) *ConnTracker {
	return &ConnTracker{
		client:   client,
		store:    st,
		interval: interval,
		active:   make(map[string]*trackedConn),
		ring:     newActivityStore(),
	}
}

// SetClient updates the Mihomo API client atomically (safe for dynamic managed kernel starts).
func (t *ConnTracker) SetClient(c *mihomo.Client) {
	t.mu.Lock()
	changed := t.client != c
	t.client = c
	if c == nil || changed {
		t.clientEpoch++
		t.resetLocked()
	}
	t.mu.Unlock()
}

func (t *ConnTracker) resetLocked() {
	t.connected = false
	t.hasTotals = false
	t.counters = KernelCounters{}
	t.lastUploadTotal = 0
	t.lastDownloadTotal = 0
	t.lastTotalsAt = time.Time{}
	t.currentUpBps = 0
	t.currentDownBps = 0
	t.lastPollAt = time.Time{}
	t.lastError = ""
	t.resetConnectionsLocked()
	t.mihomoVersionMu.Lock()
	t.mihomoVersion = ""
	t.mihomoVersionMu.Unlock()
}

func (t *ConnTracker) resetConnectionsLocked() {
	t.active = make(map[string]*trackedConn)
	if t.ring != nil {
		// Clear stale per-connection rings while retaining pending minute buckets for flush.
		clear(t.ring.conns)
		t.ring.weakest = nil
	}
}

func (t *ConnTracker) getClient() *mihomo.Client {
	c, _ := t.getClientAndEpoch()
	return c
}

func (t *ConnTracker) getClientAndEpoch() (*mihomo.Client, uint64) {
	t.mu.RLock()
	c, epoch := t.client, t.clientEpoch
	t.mu.RUnlock()
	return c, epoch
}

// PollOnce triggers a single connection poll tick immediately (no-op when client is nil).
func (t *ConnTracker) PollOnce(ctx context.Context) {
	t.tick(ctx)
}

// SetLogger attaches the unified structured logger (optional).
func (t *ConnTracker) SetLogger(logs *logging.Manager) {
	t.mu.Lock()
	t.logs = logs
	t.mu.Unlock()
}

func (t *ConnTracker) emitLog(level, msg string, opts ...logging.Option) {
	t.mu.RLock()
	logs := t.logs
	t.mu.RUnlock()
	if logs != nil {
		logs.Emit("collector", level, msg, opts...)
		return
	}
	log.Print(msg)
}

func (t *ConnTracker) Run(ctx context.Context) {
	ch := make(chan []store.ConnSession, sessionQueueCap)
	t.writerMu.Lock()
	t.sessionCh = ch
	t.writerMu.Unlock()
	t.sessionWG.Add(1)
	go t.runSessionWriter(ctx, ch)

	t.tick(ctx)
	ticker := time.NewTicker(t.interval)
	flushTicker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	defer flushTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			t.stopSessionWriter(ch)
			flushCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = t.FlushActivityBuckets(flushCtx, time.Now().UTC(), true)
			cancel()
			return
		case <-ticker.C:
			t.tick(ctx)
		case now := <-flushTicker.C:
			if err := t.FlushActivityBuckets(ctx, now.UTC(), false); err != nil {
				t.emitLog("error", fmt.Sprintf("FlushActivityBuckets failed: %v", err))
			}
		}
	}
}

func (t *ConnTracker) stopSessionWriter(ch chan []store.ConnSession) {
	t.writerMu.Lock()
	if t.sessionCh == ch {
		t.sessionCh = nil
	}
	close(ch)
	t.writerMu.Unlock()
	t.sessionWG.Wait()
}

func (t *ConnTracker) runSessionWriter(ctx context.Context, ch <-chan []store.ConnSession) {
	defer t.sessionWG.Done()
	for batch := range ch {
		if len(batch) == 0 || t.store == nil {
			continue
		}
		if ctx.Err() != nil {
			t.drainSessions(batch, ch)
			return
		}
		if err := t.store.InsertConnSessions(ctx, batch); err != nil {
			if ctx.Err() != nil {
				t.drainSessions(batch, ch)
				return
			}
			t.emitLog("error", fmt.Sprintf("store.InsertConnSessions failed (%d rows): %v", len(batch), err))
		}
	}
}

func (t *ConnTracker) drainSessions(first []store.ConnSession, ch <-chan []store.ConnSession) {
	drainCtx, cancel := context.WithTimeout(context.Background(), sessionDrainTimeout)
	defer cancel()

	skippedBatches := 0
	skippedRows := 0
	write := func(batch []store.ConnSession) {
		if len(batch) == 0 || t.store == nil {
			return
		}
		if drainCtx.Err() != nil {
			skippedBatches++
			skippedRows += len(batch)
			return
		}
		if err := t.store.InsertConnSessions(drainCtx, batch); err != nil {
			t.emitLog("error", fmt.Sprintf("store.InsertConnSessions failed (%d rows): %v", len(batch), err))
		}
	}

	write(first)
	for batch := range ch {
		write(batch)
	}
	if skippedBatches > 0 {
		t.emitLog("warn", fmt.Sprintf("session writer drain timed out (%s); skipped %d batches (%d rows)", sessionDrainTimeout, skippedBatches, skippedRows))
	}
}

// DroppedStats returns cumulative closed-session batches and rows dropped due to backpressure.
func (t *ConnTracker) DroppedStats() (batches, rows int64) {
	if t == nil {
		return 0, 0
	}
	return t.droppedBatches.Load(), t.droppedRows.Load()
}

func (t *ConnTracker) persistClosedSessions(ctx context.Context, closed []store.ConnSession) {
	if len(closed) == 0 || t.store == nil {
		return
	}
	t.writerMu.RLock()
	ch := t.sessionCh
	if ch != nil {
		select {
		case ch <- closed:
			t.writerMu.RUnlock()
			return
		default:
			t.writerMu.RUnlock()
			droppedB := t.droppedBatches.Add(1)
			droppedR := t.droppedRows.Add(int64(len(closed)))
			nowNano := time.Now().UnixNano()
			last := t.lastDropWarnAt.Load()
			if nowNano-last >= int64(sessionDropWarnInterval) && t.lastDropWarnAt.CompareAndSwap(last, nowNano) {
				t.emitLog("warn", fmt.Sprintf(
					"closed session queue full (cap=%d); dropped batch of %d rows (total dropped=%d batches / %d rows)",
					sessionQueueCap, len(closed), droppedB, droppedR,
				))
			}
			return
		}
	}
	t.writerMu.RUnlock()

	// Keep PollOnce synchronous when invoked directly outside Run().
	if err := t.store.InsertConnSessions(ctx, closed); err != nil {
		t.emitLog("error", fmt.Sprintf("store.InsertConnSessions failed (%d rows): %v", len(closed), err))
	}
}

func (t *ConnTracker) tick(ctx context.Context) {
	t.pollMu.Lock()
	defer t.pollMu.Unlock()

	client, epoch := t.getClientAndEpoch()
	if client == nil {
		t.mu.Lock()
		if t.clientEpoch == epoch {
			t.connected = false
		}
		t.mu.Unlock()
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	snap, err := client.Connections(reqCtx)
	sampleAt := time.Now().UTC()
	if err != nil {
		t.mu.Lock()
		if t.clientEpoch != epoch {
			t.mu.Unlock()
			return
		}
		wasConnected := t.connected
		t.connected = false
		t.lastError = redact.Text(err.Error())
		t.mu.Unlock()
		if wasConnected {
			t.emitLog("warn", fmt.Sprintf("mihomo /connections disconnected: %s", redact.Text(err.Error())))
		}
		return
	}

	if t.GetMihomoVersion() == "" {
		if v, verr := client.Version(reqCtx); verr == nil && v.Version != "" {
			// Keep lock ordering consistent with resetLocked(): mu -> mihomoVersionMu.
			t.mu.RLock()
			if t.clientEpoch == epoch {
				t.mihomoVersionMu.Lock()
				t.mihomoVersion = v.Version
				t.mihomoVersionMu.Unlock()
			}
			t.mu.RUnlock()
		}
	}

	closed := t.ingestSnapshotForEpoch(snap.Connections, snap.UploadTotal, snap.DownloadTotal, sampleAt, snap.HasTotals, epoch, true)
	if len(closed) > 0 {
		t.persistClosedSessions(ctx, closed)
		for _, cs := range closed {
			if cs.CliffBucket != "" && cs.IsAIHost {
				t.emitLog("info",
					fmt.Sprintf("idle close near timing window (%s) dur=%dms idle=%dms", cs.CliffBucket, cs.DurationMS, cs.IdleBeforeCloseMS),
					logging.WithConnID(cs.ConnID),
					logging.WithGroup(cs.ChainHead),
				)
			}
		}
	}
}

// Mihomo marks internal dialer connections as Inner with no rule. Their
// per-connection counters include wrapped traffic, but the kernel does not
// add these bytes to its global totals. A chain name or bare IP is ambiguous.
func internalTransport(c *mihomo.Connection) bool {
	return strings.EqualFold(c.Metadata.Type, "Inner") && c.Rule == "" && c.Payload == ""
}

// IngestSnapshot updates tracked active connections and returns sessions that disappeared
// since the previous snapshot. Exported for deterministic unit testing.
func (t *ConnTracker) IngestSnapshot(conns []mihomo.Connection, now time.Time) []store.ConnSession {
	return t.ingestSnapshotForEpoch(conns, 0, 0, now, false, 0, false)
}

// IngestSnapshotWithTotals also detects Mihomo counter resets (restarts) and clears
// the in-memory baseline without emitting bogus drop/cliff events.
func (t *ConnTracker) IngestSnapshotWithTotals(conns []mihomo.Connection, uploadTotal, downloadTotal int64, now time.Time) []store.ConnSession {
	return t.ingestSnapshotForEpoch(conns, uploadTotal, downloadTotal, now, true, 0, false)
}

func (t *ConnTracker) ingestSnapshotForEpoch(conns []mihomo.Connection, uploadTotal, downloadTotal int64, now time.Time, trackTotals bool, expectedEpoch uint64, checkEpoch bool) []store.ConnSession {
	var warnMsg string
	isGap := false
	gapThreshold := 10 * t.interval

	t.mu.Lock()
	if checkEpoch && t.clientEpoch != expectedEpoch {
		t.mu.Unlock()
		return nil
	}
	t.connected = true
	t.lastPollAt = now
	t.lastError = ""

	// Keep the raw sample independent from the rate baseline, which can lag
	// fast polls. Never carry a stale counter epoch across missing evidence.
	if trackTotals {
		if t.counters.ObservedAt.IsZero() || uploadTotal < t.counters.UpBytes || downloadTotal < t.counters.DownBytes {
			t.counters.EpochObservedAt = now
		}
		t.counters.ObservedAt = now
		t.counters.UpBytes, t.counters.DownBytes = uploadTotal, downloadTotal
	} else {
		t.counters = KernelCounters{}
	}

	if uploadTotal > 0 || downloadTotal > 0 {
		if t.hasTotals && (uploadTotal < t.lastUploadTotal || downloadTotal < t.lastDownloadTotal) {
			t.resetConnectionsLocked()
			t.hasTotals = true
			t.lastUploadTotal = uploadTotal
			t.lastDownloadTotal = downloadTotal
			t.lastTotalsAt = now
			t.currentUpBps = 0
			t.currentDownBps = 0
			warnMsg = "mihomo counters reset detected; clearing active baseline without emitting drop events"
		} else if t.hasTotals && !t.lastTotalsAt.IsZero() && gapThreshold > 0 && now.Sub(t.lastTotalsAt) > gapThreshold {
			isGap = true
			t.lastUploadTotal = uploadTotal
			t.lastDownloadTotal = downloadTotal
			t.lastTotalsAt = now
			t.currentUpBps = 0
			t.currentDownBps = 0
			warnMsg = "poll gap detected (system sleep or stall); resetting rate baseline and skipping cliff attribution for this tick"
		} else if t.hasTotals && !t.lastTotalsAt.IsZero() {
			if dt := now.Sub(t.lastTotalsAt); dt >= 200*time.Millisecond {
				secs := dt.Seconds()
				upDelta := uploadTotal - t.lastUploadTotal
				downDelta := downloadTotal - t.lastDownloadTotal
				if upDelta < 0 {
					t.currentUpBps = 0
				} else {
					t.currentUpBps = int64(float64(upDelta) / secs)
				}
				if downDelta < 0 {
					t.currentDownBps = 0
				} else {
					t.currentDownBps = int64(float64(downDelta) / secs)
				}
				t.lastUploadTotal = uploadTotal
				t.lastDownloadTotal = downloadTotal
				t.lastTotalsAt = now
			}
		} else {
			t.hasTotals = true
			t.lastUploadTotal = uploadTotal
			t.lastDownloadTotal = downloadTotal
			t.lastTotalsAt = now
			t.currentUpBps = 0
			t.currentDownBps = 0
		}
	} else if trackTotals && t.hasTotals && (t.lastUploadTotal > 0 || t.lastDownloadTotal > 0) {
		if !t.lastTotalsAt.IsZero() && gapThreshold > 0 && now.Sub(t.lastTotalsAt) > gapThreshold {
			isGap = true
		}
		// Zeroed totals after non-zero traffic indicate a kernel restart with no traffic yet;
		// clear active baseline so previously tracked connections do not emit bogus drops.
		if len(t.active) > 0 {
			warnMsg = "mihomo counters reset to zero detected; clearing active baseline without emitting drop events"
		}
		t.resetConnectionsLocked()
		t.currentUpBps = 0
		t.currentDownBps = 0
		t.lastUploadTotal = 0
		t.lastDownloadTotal = 0
		t.lastTotalsAt = now
	}

	// Mark survivors before admitting new rings. Reuse the active index instead
	// of allocating a second ID map on every poll. Timestamps can repeat.
	for i := range conns {
		if tc := t.active[conns[i].ID]; tc != nil {
			tc.seen = true
		}
	}
	if t.ring != nil {
		t.ring.markMissing(t.active, now)
	}
	aiMatcher := store.SnapshotLongConnMatcher()
	preExistingThreshold := 2 * t.interval
	if preExistingThreshold < 5*time.Second {
		preExistingThreshold = 5 * time.Second
	}

	for _, c := range conns {
		if c.ID == "" {
			continue
		}

		host := strings.TrimSpace(c.Metadata.Host)
		if host == "" {
			host = strings.TrimSpace(c.Metadata.SniffHost)
		}
		prev := t.active[c.ID]
		reused := prev != nil && (c.Upload < prev.upBytes || c.Download < prev.downBytes)
		if prev != nil && !reused {
			upDelta := c.Upload - prev.upBytes
			downDelta := c.Download - prev.downBytes
			if upDelta > 0 || downDelta > 0 {
				prev.lastActiveTS = now
			}
			prev.upBytes = c.Upload
			prev.downBytes = c.Download
			if prev.host == "" && host != "" {
				prev.host = host
				if !redact.ShouldRedactDstIP(host, c.Chains) {
					prev.dstIP = strings.TrimSpace(c.Metadata.DestinationIP)
				}
			}
			if len(c.Chains) > 0 && !slices.Equal(prev.chain, c.Chains) {
				prev.chain = slices.Clone(c.Chains)
			}
			// Clear dstIP if a later chain update routes through a relay group.
			if prev.dstIP != "" && redact.ShouldRedactDstIP(prev.host, prev.chain) {
				prev.dstIP = ""
			}
			if c.Rule != "" {
				prev.rule = c.Rule
				prev.rulePayload = c.Payload
			}
			if c.Metadata.Type != "" || c.Rule != "" || c.Payload != "" {
				prev.isTransport = internalTransport(&c) && prev.rule == "" && prev.rulePayload == ""
			}
			prev.isAIHost = prev.isAIHost || aiMatcher.Match(prev.host, prev.chain)
			idleMS := now.Sub(prev.lastActiveTS).Milliseconds()
			if idleMS < 0 {
				idleMS = 0
			}
			if t.ring != nil {
				t.ring.recordConnTick(prev.id, prev.isAIHost, prev.isTransport, prev.openTS, now, upDelta, downDelta, idleMS, false, "", prev.chain)
			}
		} else {
			if reused && t.ring != nil {
				// A counter regression can reuse both ID and start timestamp.
				if old := t.ring.conns[c.ID]; old != nil {
					old.closed = true
				}
			}
			openTS := parseMihomoStart(c.Start, now)
			chain := slices.Clone(c.Chains)
			dstIP := strings.TrimSpace(c.Metadata.DestinationIP)
			if redact.ShouldRedactDstIP(host, chain) {
				dstIP = ""
			}
			lastActive := now
			if openTS.After(now) {
				openTS = now
			}
			isAI := aiMatcher.Match(host, chain)
			isTransport := internalTransport(&c)
			t.active[c.ID] = &trackedConn{
				id:           c.ID,
				host:         host,
				dstIP:        dstIP,
				dstPort:      strings.TrimSpace(c.Metadata.DestinationPort),
				network:      strings.ToLower(strings.TrimSpace(c.Metadata.Network)),
				process:      connectionProcess(c.Metadata),
				rule:         c.Rule,
				rulePayload:  c.Payload,
				chain:        chain,
				openTS:       openTS,
				lastActiveTS: lastActive,
				seen:         true,
				upBytes:      c.Upload,
				downBytes:    c.Download,
				isAIHost:     isAI,
				isTransport:  isTransport,
			}
			upDelta, downDelta := c.Upload, c.Download
			if !reused && now.Sub(openTS) > preExistingThreshold {
				// Pre-existing connection predates our first observation; use initial counters as baseline.
				upDelta, downDelta = 0, 0
			}
			if t.ring != nil {
				t.ring.recordConnTick(c.ID, isAI, isTransport, openTS, now, upDelta, downDelta, 0, false, "", chain)
			}
		}
	}

	closed := make([]store.ConnSession, 0)
	for id, tc := range t.active {
		if tc.seen {
			tc.seen = false
			continue
		}
		delete(t.active, id)
		durationMS := now.Sub(tc.openTS).Milliseconds()
		if durationMS < 0 {
			durationMS = 0
		}
		idleMS := now.Sub(tc.lastActiveTS).Milliseconds()
		if idleMS < 0 {
			idleMS = 0
		}
		if idleMS > durationMS {
			idleMS = durationMS
		}
		chainHead := ""
		if len(tc.chain) > 0 {
			chainHead = tc.chain[0]
		}
		cliffBucket := ""
		if !isGap {
			cliffBucket = store.ClassifyTrueCliffBucket(durationMS, idleMS, chainHead, tc.chain)
		}
		if t.ring != nil {
			t.ring.recordConnTick(tc.id, tc.isAIHost, tc.isTransport, tc.openTS, now, 0, 0, idleMS, true, cliffBucket, tc.chain)
		}
		closed = append(closed, store.ConnSession{
			ConnID:            tc.id,
			Host:              tc.host,
			DstIP:             tc.dstIP,
			DstPort:           tc.dstPort,
			Network:           tc.network,
			Process:           tc.process,
			Rule:              tc.rule,
			RulePayload:       tc.rulePayload,
			Chain:             tc.chain,
			ChainHead:         chainHead,
			OpenTS:            tc.openTS,
			CloseTS:           now,
			DurationMS:        durationMS,
			LastActiveTS:      tc.lastActiveTS,
			IdleBeforeCloseMS: idleMS,
			UpBytes:           tc.upBytes,
			DownBytes:         tc.downBytes,
			CliffBucket:       cliffBucket,
			IsAIHost:          tc.isAIHost,
			IsTransport:       tc.isTransport,
		})
	}
	t.mu.Unlock()
	if warnMsg != "" {
		t.emitLog("warn", warnMsg)
	}
	return closed
}

// KernelCounters are cumulative since the kernel last reset its counters.
// EpochObservedAt is the first sample we observed in this epoch, not the
// kernel start time. A zero ObservedAt means no fresh sample is available.
type KernelCounters struct {
	UpBytes, DownBytes          int64
	ObservedAt, EpochObservedAt time.Time
}

// ActiveSummary contains the connection totals needed by the overview page.
type ActiveSummary struct {
	Kernel                               KernelCounters
	Count                                int
	UpBytes, DownBytes                   int64
	TransportUpBytes, TransportDownBytes int64
	LongestAIDurationMS                  int64
}

// ActiveSummary avoids copying chains and sorting rows for aggregate-only callers.
func (t *ConnTracker) ActiveSummary(now time.Time) ActiveSummary {
	t.mu.RLock()
	defer t.mu.RUnlock()
	result := ActiveSummary{Count: len(t.active)}
	if t.connected && !t.counters.ObservedAt.IsZero() && now.Sub(t.counters.ObservedAt) <= 5*time.Second {
		result.Kernel = t.counters
	}
	for _, c := range t.active {
		if c.isTransport {
			result.TransportUpBytes += c.upBytes
			result.TransportDownBytes += c.downBytes
			continue
		}
		result.UpBytes += c.upBytes
		result.DownBytes += c.downBytes
		if c.isAIHost {
			result.LongestAIDurationMS = max(result.LongestAIDurationMS, now.Sub(c.openTS).Milliseconds())
		}
	}
	return result
}

func (t *ConnTracker) Active(now time.Time) []ActiveConnection {
	t.mu.RLock()
	out := make([]ActiveConnection, 0, len(t.active))
	for _, tc := range t.active {
		dur := now.Sub(tc.openTS).Milliseconds()
		if dur < 0 {
			dur = 0
		}
		idle := now.Sub(tc.lastActiveTS).Milliseconds()
		if idle < 0 {
			idle = 0
		}
		if idle > dur {
			idle = dur
		}
		chainCopy := make([]string, len(tc.chain))
		copy(chainCopy, tc.chain)
		out = append(out, ActiveConnection{
			ID:          tc.id,
			Host:        tc.host,
			DstIP:       tc.dstIP,
			DstPort:     tc.dstPort,
			Network:     tc.network,
			Process:     tc.process,
			Rule:        tc.rule,
			RulePayload: tc.rulePayload,
			Chain:       chainCopy,
			OpenTS:      tc.openTS,
			DurationMS:  dur,
			IdleMS:      idle,
			UpBytes:     tc.upBytes,
			DownBytes:   tc.downBytes,
			IsAIHost:    tc.isAIHost,
			IsTransport: tc.isTransport,
		})
	}
	t.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].DurationMS != out[j].DurationMS {
			return out[i].DurationMS > out[j].DurationMS
		}
		return out[i].OpenTS.Before(out[j].OpenTS)
	})
	return out
}

func (t *ConnTracker) GroupActivity(group string, window time.Duration, now time.Time) ActivitySeries {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.ring == nil {
		return ActivitySeries{Scope: "group", ResolutionS: 1, Segments: []ActivitySegment{}}
	}
	return t.ring.readGroup(group, window, now)
}

func (t *ConnTracker) ConnActivity(connID string, window time.Duration, now time.Time) (ActivitySeries, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.ring == nil {
		return ActivitySeries{Scope: "conn", ResolutionS: 1, Segments: []ActivitySegment{}}, false
	}
	return t.ring.readConn(connID, window, now)
}

// FlushActivityBuckets persists completed 60s activity buckets (or all buckets if includeCurrent=true)
// into SQLite activity_buckets. Pending buckets remain intact until the DB upsert succeeds so no
// buckets are lost on transient write errors.
func (t *ConnTracker) FlushActivityBuckets(ctx context.Context, now time.Time, includeCurrent bool) error {
	t.flushMu.Lock()
	defer t.flushMu.Unlock()

	if t.store == nil {
		t.mu.Lock()
		if t.ring != nil {
			_ = t.ring.drainBuckets(now, includeCurrent)
		}
		t.lastFlushAt = now
		t.mu.Unlock()
		return nil
	}

	t.mu.Lock()
	var snaps []pendingBucketSnapshot
	if t.ring != nil {
		snaps = t.ring.snapshotBuckets(now, includeCurrent)
	}
	t.mu.Unlock()

	if len(snaps) == 0 {
		t.mu.Lock()
		t.lastFlushAt = now
		t.mu.Unlock()
		return nil
	}

	buckets := make([]store.ActivityBucket, len(snaps))
	for i := range snaps {
		buckets[i] = snaps[i].bucket
	}
	if err := t.store.UpsertActivityBuckets(ctx, buckets); err != nil {
		return err
	}

	t.mu.Lock()
	if t.ring != nil {
		t.ring.commitFlushedBuckets(snaps)
	}
	t.lastFlushAt = now
	t.mu.Unlock()
	return nil
}

// CurrentRate returns the latest aggregate upload/download bytes-per-second rate.
// Returns (0, 0) when no totals baseline exists or the last update is older than 5 seconds.
func (t *ConnTracker) CurrentRate(now time.Time) (upBps, downBps int64) {
	if t == nil {
		return 0, 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if !t.hasTotals || t.lastTotalsAt.IsZero() || now.Sub(t.lastTotalsAt) > 5*time.Second {
		return 0, 0
	}
	return t.currentUpBps, t.currentDownBps
}

func (t *ConnTracker) Connected() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.connected
}

func (t *ConnTracker) GetMihomoVersion() string {
	t.mihomoVersionMu.RLock()
	defer t.mihomoVersionMu.RUnlock()
	return t.mihomoVersion
}

func (t *ConnTracker) FindChainByHost(host string) []string {
	target := strings.ToLower(strings.TrimSpace(host))
	t.mu.RLock()
	defer t.mu.RUnlock()
	var best []string
	var bestOpen time.Time
	for _, tc := range t.active {
		if strings.ToLower(tc.host) == target {
			if best == nil || tc.openTS.After(bestOpen) {
				cp := make([]string, len(tc.chain))
				copy(cp, tc.chain)
				best = cp
				bestOpen = tc.openTS
			}
		}
	}
	return best
}

func connectionProcess(meta mihomo.Metadata) string {
	if p := strings.TrimSpace(meta.Process); p != "" {
		return p
	}
	rawPath := strings.TrimSpace(meta.ProcessPath)
	if rawPath == "" {
		return ""
	}
	base := rawPath
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	return website.NormalizeProcess(base)
}

func parseMihomoStart(raw string, fallback time.Time) time.Time {
	if raw == "" {
		return fallback
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC()
	}
	return fallback
}
