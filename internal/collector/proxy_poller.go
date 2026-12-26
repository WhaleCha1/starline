package collector

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/store"
)

type healthState struct {
	alive      bool
	delayMS    int
	recordedAt time.Time
}

// ProxyPoller snapshots Mihomo /proxies health metrics every interval and detects
// policy group `now` switches into proxy_switches.
type ProxyPoller struct {
	client   *mihomo.Client
	store    *store.Store
	interval time.Duration
	logs     *logging.Manager

	pollMu          sync.Mutex // serializes tick() across Run() and concurrent PollOnce()
	mu              sync.RWMutex
	clientEpoch     uint64 // guarded by mu; bumped whenever client changes or clears
	lastNow         map[string]string
	lastExpectedAt  map[string]time.Time
	lastHealthState map[string]healthState
	latest          map[string]mihomo.ProxyInfo
}

func NewProxyPoller(client *mihomo.Client, st *store.Store, interval time.Duration) *ProxyPoller {
	return &ProxyPoller{
		client:          client,
		store:           st,
		interval:        interval,
		lastNow:         make(map[string]string),
		lastExpectedAt:  make(map[string]time.Time),
		lastHealthState: make(map[string]healthState),
		latest:          make(map[string]mihomo.ProxyInfo),
	}
}

const (
	expectedSwitchTTL   = 10 * time.Second
	leafHealthHeartbeat = 5 * time.Minute
	leafDelayThreshold  = 15
)

// SetClient updates the Mihomo API client atomically (safe for dynamic managed kernel starts).
func (p *ProxyPoller) SetClient(c *mihomo.Client) {
	p.mu.Lock()
	changed := p.client != c
	p.client = c
	if c == nil || changed {
		p.clientEpoch++
		p.latest = make(map[string]mihomo.ProxyInfo)
		p.lastNow = make(map[string]string)
		p.lastExpectedAt = make(map[string]time.Time)
		p.lastHealthState = make(map[string]healthState)
	}
	p.mu.Unlock()
}

func (p *ProxyPoller) getClient() *mihomo.Client {
	c, _ := p.getClientAndEpoch()
	return c
}

func (p *ProxyPoller) getClientAndEpoch() (*mihomo.Client, uint64) {
	p.mu.RLock()
	c, epoch := p.client, p.clientEpoch
	p.mu.RUnlock()
	return c, epoch
}

// PollOnce triggers a single /proxies snapshot immediately (no-op when client is nil).
func (p *ProxyPoller) PollOnce(ctx context.Context) {
	p.tick(ctx, time.Now().UTC())
}

// SetLogger attaches the unified structured logger (optional).
func (p *ProxyPoller) SetLogger(logs *logging.Manager) {
	p.mu.Lock()
	p.logs = logs
	p.mu.Unlock()
}

// RecordExpectedSwitch updates the poller's baseline after a control-plane API switch so
// the next poll (and any in-flight poll started earlier) does not emit a duplicate proxy_switches row.
func (p *ProxyPoller) RecordExpectedSwitch(group, now string) {
	p.recordExpectedSwitchAt(group, now, time.Now().UTC())
}

func (p *ProxyPoller) recordExpectedSwitchAt(group, now string, at time.Time) {
	if group == "" || now == "" {
		return
	}
	p.mu.Lock()
	p.lastNow[group] = now
	p.lastExpectedAt[group] = at
	if info, ok := p.latest[group]; ok {
		info.Now = now
		p.latest[group] = info
	}
	p.mu.Unlock()
}

func (p *ProxyPoller) Run(ctx context.Context) {
	p.tick(ctx, time.Now().UTC())
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			p.tick(ctx, now.UTC())
		}
	}
}

func (p *ProxyPoller) tick(ctx context.Context, now time.Time) {
	p.pollMu.Lock()
	defer p.pollMu.Unlock()

	client, epoch := p.getClientAndEpoch()
	if client == nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	startedAt := time.Now().UTC()
	proxies, err := client.Proxies(reqCtx)
	if err != nil {
		p.mu.RLock()
		stale := p.clientEpoch != epoch
		p.mu.RUnlock()
		if stale {
			return
		}
		msg := fmt.Sprintf("mihomo /proxies poll failed: %s", redact.Text(err.Error()))
		p.emitLog("warn", msg, "")
		return
	}

	records, switches := p.ingestProxiesForEpoch(proxies, startedAt, now, epoch, true)

	if p.store != nil {
		if len(records) > 0 {
			if err := p.store.InsertProxyHealthBatch(ctx, records); err != nil {
				p.emitLog("error", fmt.Sprintf("store.InsertProxyHealthBatch failed: %v", err), "")
			}
		}
		if len(switches) > 0 {
			if err := p.store.InsertProxySwitchesBatch(ctx, switches); err != nil {
				p.emitLog("error", fmt.Sprintf("store.InsertProxySwitchesBatch failed (%d rows): %v", len(switches), err), "")
			} else {
				for _, sw := range switches {
					p.emitLog("info", fmt.Sprintf("proxy switch detected: %s -> %s", sw.FromNode, sw.ToNode), sw.GroupName)
				}
			}
		}
	}
}

// ingestProxies updates in-memory snapshots and returns health records and detected external switches.
// Kept separate from tick() for deterministic unit testing of RecordExpectedSwitch deduplication.
func (p *ProxyPoller) ingestProxies(proxies map[string]mihomo.ProxyInfo, pollStartedAt, now time.Time) ([]store.ProxyHealthRecord, []store.ProxySwitchRecord) {
	return p.ingestProxiesForEpoch(proxies, pollStartedAt, now, 0, false)
}

func (p *ProxyPoller) ingestProxiesForEpoch(proxies map[string]mihomo.ProxyInfo, pollStartedAt, now time.Time, expectedEpoch uint64, checkEpoch bool) ([]store.ProxyHealthRecord, []store.ProxySwitchRecord) {
	records := make([]store.ProxyHealthRecord, 0, len(proxies))
	switches := make([]store.ProxySwitchRecord, 0)

	p.mu.Lock()
	if checkEpoch && p.clientEpoch != expectedEpoch {
		p.mu.Unlock()
		return nil, nil
	}
	for name, info := range proxies {
		isGroup := mihomo.IsGroupType(info.Type)
		if isGroup {
			expAt, hasExp := p.lastExpectedAt[name]
			if hasExp && now.Sub(expAt) > expectedSwitchTTL {
				delete(p.lastExpectedAt, name)
				hasExp = false
			}
			if hasExp && pollStartedAt.Before(expAt) {
				// Snapshot predates an API switch; keep the expected baseline and skip switch diff.
				info.Now = p.lastNow[name]
				proxies[name] = info
			} else {
				if hasExp {
					delete(p.lastExpectedAt, name)
				}
				if prev, had := p.lastNow[name]; had && info.Now != "" && prev != info.Now {
					switches = append(switches, store.ProxySwitchRecord{
						TS:        now,
						GroupName: name,
						FromNode:  prev,
						ToNode:    info.Now,
						Source:    "poller",
					})
				}
				if info.Now != "" {
					p.lastNow[name] = info.Now
				}
			}
		}

		delay := latestDelay(mihomo.EffectiveHistory(proxies, name))
		if isGroup {
			records = append(records, store.ProxyHealthRecord{
				TS:        now,
				GroupName: name,
				NodeName:  name,
				ProxyType: info.Type,
				Alive:     info.Alive,
				DelayMS:   delay,
			})
		} else if len(info.History) > 0 {
			prev, seen := p.lastHealthState[name]
			if !seen ||
				prev.alive != info.Alive ||
				absInt(delay-prev.delayMS) >= leafDelayThreshold ||
				now.Sub(prev.recordedAt) >= leafHealthHeartbeat {
				records = append(records, store.ProxyHealthRecord{
					TS:        now,
					GroupName: name,
					NodeName:  name,
					ProxyType: info.Type,
					Alive:     info.Alive,
					DelayMS:   delay,
				})
				p.lastHealthState[name] = healthState{
					alive:      info.Alive,
					delayMS:    delay,
					recordedAt: now,
				}
			}
		}
	}
	for name := range p.lastNow {
		if info, ok := proxies[name]; !ok || !mihomo.IsGroupType(info.Type) {
			delete(p.lastNow, name)
		}
	}
	for name := range p.lastExpectedAt {
		if info, ok := proxies[name]; !ok || !mihomo.IsGroupType(info.Type) {
			delete(p.lastExpectedAt, name)
		}
	}
	for name := range p.lastHealthState {
		if _, ok := proxies[name]; !ok {
			delete(p.lastHealthState, name)
		}
	}
	p.latest = proxies
	p.mu.Unlock()
	return records, switches
}

func (p *ProxyPoller) Snapshot() map[string]mihomo.ProxyInfo {
	p.mu.RLock()
	defer p.mu.RUnlock()
	cp := make(map[string]mihomo.ProxyInfo, len(p.latest))
	for k, v := range p.latest {
		cp[k] = v
	}
	return cp
}

func (p *ProxyPoller) emitLog(level, msg, group string) {
	p.mu.RLock()
	logs := p.logs
	p.mu.RUnlock()
	if logs != nil {
		if group != "" {
			logs.Emit("collector", level, msg, logging.WithGroup(group))
		} else {
			logs.Emit("collector", level, msg)
		}
		return
	}
	log.Print(msg)
}

func latestDelay(hist []mihomo.DelayHistory) int {
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].Delay > 0 {
			return hist[i].Delay
		}
	}
	return 0
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
