package collector

import (
	"math"
	"sort"
	"strings"
	"time"
	"unsafe"

	"starline/internal/store"
)

const (
	ActivityRingSlots   = 900 // 15min x 1s
	MaxTrackedConnRings = 64  // Cap per-connection ring buffers; prefer is_ai_host=true
	AllGroupsKey        = "__all__"
	MaxGroupRings       = 40 // Safety ceiling so total ring memory stays <= 2 MB
)

const (
	ActivityStateEmpty uint8 = iota
	ActivityStateUpload
	ActivityStateDownload
	ActivityStateIdle
	ActivityStateDrop
)

const (
	cliffNone uint8 = iota
	cliff59s
	cliff89s
	cliff119s
	cliff179s
)

func encodeCliff(bucket string) uint8 {
	switch bucket {
	case "59s":
		return cliff59s
	case "89s":
		return cliff89s
	case "119s":
		return cliff119s
	case "179s":
		return cliff179s
	default:
		return cliffNone
	}
}

func decodeCliff(code uint8) string {
	switch code {
	case cliff59s:
		return "59s"
	case cliff89s:
		return "89s"
	case cliff119s:
		return "119s"
	case cliff179s:
		return "179s"
	default:
		return ""
	}
}

func stateString(s uint8) string {
	switch s {
	case ActivityStateUpload:
		return "upload"
	case ActivityStateDownload:
		return "download"
	case ActivityStateIdle:
		return "idle"
	case ActivityStateDrop:
		return "drop"
	default:
		return "idle"
	}
}

func satUint32(v int64) uint32 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

func satUint16(v int64) uint16 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(v)
}

func satUint8(v int64) uint8 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint8 {
		return math.MaxUint8
	}
	return uint8(v)
}

// connRingSlot is intentionally packed to 16 bytes (64 * 900 * 16 = 921,600 bytes).
type connRingSlot struct {
	tsSec     uint32
	upDelta   uint32
	downDelta uint32
	idleSec   uint16
	state     uint8
	cliffCode uint8
}

// groupRingSlot is intentionally packed to 20 bytes (40 * 900 * 20 = 720,000 bytes).
type groupRingSlot struct {
	tsSec      uint32
	upDelta    uint32
	downDelta  uint32
	idleSec    uint16
	tailNodeID uint16
	dropCount  uint8
	cliffCount uint8
	state      uint8
	cliffCode  uint8
}

// PeakSlotMemoryBytes returns the worst-case slot array allocation for memory guard tests.
func PeakSlotMemoryBytes() int {
	return MaxTrackedConnRings*ActivityRingSlots*int(unsafe.Sizeof(connRingSlot{})) +
		MaxGroupRings*ActivityRingSlots*int(unsafe.Sizeof(groupRingSlot{}))
}

type connRank struct {
	id       string
	isAIHost bool
	openTS   time.Time
	lastTS   time.Time
	closed   bool
}

type connRing struct {
	connRank
	head  int
	count int
	slots [ActivityRingSlots]connRingSlot
}

func (r *connRing) push(s connRingSlot) {
	if r.count > 0 {
		lastIdx := (r.head - 1 + ActivityRingSlots) % ActivityRingSlots
		if r.slots[lastIdx].tsSec == s.tsSec {
			prev := &r.slots[lastIdx]
			prev.upDelta = satUint32(int64(prev.upDelta) + int64(s.upDelta))
			prev.downDelta = satUint32(int64(prev.downDelta) + int64(s.downDelta))
			if s.idleSec > prev.idleSec {
				prev.idleSec = s.idleSec
			}
			if s.state == ActivityStateDrop {
				prev.state = ActivityStateDrop
				if s.cliffCode != cliffNone {
					prev.cliffCode = s.cliffCode
				}
			} else if prev.state != ActivityStateDrop {
				prev.state = pickActivityState(int64(prev.upDelta), int64(prev.downDelta), false)
			}
			return
		}
	}
	r.slots[r.head] = s
	r.head = (r.head + 1) % ActivityRingSlots
	if r.count < ActivityRingSlots {
		r.count++
	}
}

type groupRing struct {
	name  string
	head  int
	count int
	slots [ActivityRingSlots]groupRingSlot
}

func (r *groupRing) pushOrMerge(s groupRingSlot) {
	if r.count > 0 {
		lastIdx := (r.head - 1 + ActivityRingSlots) % ActivityRingSlots
		if r.slots[lastIdx].tsSec == s.tsSec {
			prev := &r.slots[lastIdx]
			prev.upDelta = satUint32(int64(prev.upDelta) + int64(s.upDelta))
			prev.downDelta = satUint32(int64(prev.downDelta) + int64(s.downDelta))
			if s.idleSec > prev.idleSec {
				prev.idleSec = s.idleSec
			}
			prev.dropCount = satUint8(int64(prev.dropCount) + int64(s.dropCount))
			prev.cliffCount = satUint8(int64(prev.cliffCount) + int64(s.cliffCount))
			if s.tailNodeID != 0 && prev.tailNodeID == 0 {
				prev.tailNodeID = s.tailNodeID
			}
			if s.cliffCode != cliffNone {
				prev.cliffCode = s.cliffCode
			}
			prev.state = pickActivityState(int64(prev.upDelta), int64(prev.downDelta), prev.dropCount > 0)
			return
		}
	}
	r.slots[r.head] = s
	r.head = (r.head + 1) % ActivityRingSlots
	if r.count < ActivityRingSlots {
		r.count++
	}
}

func pickActivityState(upDelta, downDelta int64, dropped bool) uint8 {
	if dropped {
		return ActivityStateDrop
	}
	if upDelta > 0 || downDelta > 0 {
		if upDelta > downDelta {
			return ActivityStateUpload
		}
		return ActivityStateDownload
	}
	return ActivityStateIdle
}

// ActivitySegment represents one discrete bar in the ActivityStrip API response.
type ActivitySegment struct {
	TS          string `json:"ts"`
	State       string `json:"state"`
	UpDelta     int64  `json:"up_delta"`
	DownDelta   int64  `json:"down_delta"`
	IdleMS      int64  `json:"idle_ms"`
	DropCount   int64  `json:"drop_count,omitempty"`
	CliffCount  int64  `json:"cliff_count,omitempty"`
	CliffBucket string `json:"cliff_bucket,omitempty"`
	TailNode    string `json:"tail_node,omitempty"`
}

// ActivitySeries is returned by ConnTracker.GroupActivity / ConnActivity.
type ActivitySeries struct {
	Scope       string            `json:"scope"` // "group" | "conn"
	ResolutionS int               `json:"resolution_s"`
	Bucketed    bool              `json:"bucketed"`
	MaxIdleMS   int64             `json:"max_idle_ms"`
	ActiveCount int               `json:"active_count"`
	DropCount   int64             `json:"drop_count"`
	CliffCount  int64             `json:"cliff_count"`
	WindowStart string            `json:"window_start"`
	WindowEnd   string            `json:"window_end"`
	Segments    []ActivitySegment `json:"segments"`
}

type bucketAgg struct {
	upDelta    int64
	downDelta  int64
	idleMSMax  int64
	dropCount  int64
	cliffCount int64
	tailCounts map[string]int
	gen        uint64
}

type pendingBucketSnapshot struct {
	minuteTS   int64
	bucket     store.ActivityBucket
	tailCounts map[string]int
	hadGen     uint64
}

func (b *bucketAgg) addTail(node string) {
	if node == "" {
		return
	}
	if b.tailCounts == nil {
		b.tailCounts = make(map[string]int, 4)
	}
	b.tailCounts[node]++
}

func (b *bucketAgg) dominantTail() string {
	best := ""
	bestN := 0
	for k, n := range b.tailCounts {
		if n > bestN || (n == bestN && k < best) {
			best = k
			bestN = n
		}
	}
	return best
}

// activityStore holds bounded in-memory ring buffers and pending 60s SQLite bucket rollups.
// All access must be protected by ConnTracker.mu.
type activityStore struct {
	nodeIDs   map[string]uint16
	nodeNames []string // 1-indexed via nodeIDs (index 0 = "")

	groups  map[string]*groupRing
	conns   map[string]*connRing
	weakest *connRing // Cached until a retained connection changes priority.

	// Pending minute buckets: minute unix ts -> group name -> agg.
	pending map[int64]map[string]*bucketAgg
}

func newActivityStore() *activityStore {
	return &activityStore{
		nodeIDs:   make(map[string]uint16),
		nodeNames: []string{""},
		groups:    make(map[string]*groupRing),
		conns:     make(map[string]*connRing),
		pending:   make(map[int64]map[string]*bucketAgg),
	}
}

const MaxPendingBucketMinutes = 180 // Bound in-memory pending rollups (3h) if DB writes fail persistently

func (a *activityStore) internNode(name string) uint16 {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0
	}
	if id, ok := a.nodeIDs[name]; ok {
		return id
	}
	if len(a.nodeNames) >= math.MaxUint16 {
		a.pruneNodesIfFull()
	}
	if len(a.nodeNames) >= math.MaxUint16 {
		return 0
	}
	id := uint16(len(a.nodeNames))
	a.nodeNames = append(a.nodeNames, name)
	a.nodeIDs[name] = id
	return id
}

func (a *activityStore) pruneNodesIfFull() {
	used := make(map[uint16]struct{})
	for _, gr := range a.groups {
		if gr == nil || gr.count == 0 {
			continue
		}
		oldest := (gr.head - gr.count + ActivityRingSlots) % ActivityRingSlots
		for i := 0; i < gr.count; i++ {
			idx := (oldest + i) % ActivityRingSlots
			if id := gr.slots[idx].tailNodeID; id != 0 {
				used[id] = struct{}{}
			}
		}
	}
	newNames := make([]string, 1, len(used)+1)
	newIDs := make(map[string]uint16, len(used))
	remap := make(map[uint16]uint16, len(used))
	for id := range used {
		if int(id) >= len(a.nodeNames) {
			continue
		}
		name := a.nodeNames[id]
		if name == "" {
			continue
		}
		if nid, ok := newIDs[name]; ok {
			remap[id] = nid
			continue
		}
		nid := uint16(len(newNames))
		newNames = append(newNames, name)
		newIDs[name] = nid
		remap[id] = nid
	}
	for _, gr := range a.groups {
		if gr == nil || gr.count == 0 {
			continue
		}
		oldest := (gr.head - gr.count + ActivityRingSlots) % ActivityRingSlots
		for i := 0; i < gr.count; i++ {
			idx := (oldest + i) % ActivityRingSlots
			if oldID := gr.slots[idx].tailNodeID; oldID != 0 {
				gr.slots[idx].tailNodeID = remap[oldID]
			}
		}
	}
	a.nodeNames = newNames
	a.nodeIDs = newIDs
}

func (a *activityStore) nodeName(id uint16) string {
	if int(id) < len(a.nodeNames) {
		return a.nodeNames[id]
	}
	return ""
}

func (a *activityStore) getOrCreateGroup(name string) *groupRing {
	if r, ok := a.groups[name]; ok {
		return r
	}
	if len(a.groups) >= MaxGroupRings && name != AllGroupsKey {
		return nil
	}
	r := &groupRing{name: name}
	a.groups[name] = r
	return r
}

// Mark disappearing connections before admission so a replacement need not
// wait for the next poll. Their drop ticks still contribute to group totals.
func (a *activityStore) markMissing(active map[string]*trackedConn, now time.Time) {
	for id, r := range a.conns {
		if tc := active[id]; !r.closed && (tc == nil || !tc.seen) {
			r.closed, r.lastTS = true, now
			a.weakest = nil
		}
	}
}

// Prefer active connections, then AI traffic, then the longest-lived streams.
// Keep recent drop history in spare slots. ID breaks ties independently of
// snapshot order or randomized map iteration.
func (r connRank) lowerPriorityThan(other connRank) bool {
	if r.closed != other.closed {
		return r.closed
	}
	if r.isAIHost != other.isAIHost {
		return !r.isAIHost
	}
	if r.closed && !r.lastTS.Equal(other.lastTS) {
		return r.lastTS.Before(other.lastTS)
	}
	if !r.openTS.Equal(other.openTS) {
		return r.openTS.After(other.openTS)
	}
	return r.id < other.id
}

func (a *activityStore) ensureConnRing(id string, isAIHost bool, openTS, now time.Time, dropped bool) *connRing {
	r := a.conns[id]
	if dropped {
		// Never evict a live stream for a single untracked drop sample.
		if r != nil {
			r.closed, r.lastTS = true, now
			a.weakest = nil
		}
		return r
	}
	if r != nil && !r.closed && r.openTS.Equal(openTS) {
		if isAIHost && !r.isAIHost {
			r.isAIHost = true
			a.weakest = nil
		}
		r.lastTS = now
		return r
	}

	incoming := connRank{id: id, isAIHost: isAIHost, openTS: openTS, lastTS: now}
	if r == nil {
		if len(a.conns) < MaxTrackedConnRings {
			r = &connRing{}
		} else {
			if a.weakest == nil {
				for _, retained := range a.conns {
					if a.weakest == nil || retained.lowerPriorityThan(a.weakest.connRank) {
						a.weakest = retained
					}
				}
			}
			r = a.weakest
			if !r.lowerPriorityThan(incoming) {
				return nil
			}
			delete(a.conns, r.id)
		}
		a.conns[id] = r
	}
	// A recycled ring (including a reopened ID) starts empty. Only the
	// count entries preceding head are visible, so no slot-array clear is needed.
	r.connRank, r.head, r.count = incoming, 0, 0
	a.weakest = nil
	return r
}

func (a *activityStore) recordBucket(minuteTS int64, groupName string, upDelta, downDelta, idleMS int64, dropped bool, cliff string, tailNode string) {
	byGroup := a.pending[minuteTS]
	if byGroup == nil {
		if len(a.pending) >= MaxPendingBucketMinutes {
			var oldest int64
			hasOldest := false
			for k := range a.pending {
				if !hasOldest || k < oldest {
					oldest = k
					hasOldest = true
				}
			}
			if hasOldest {
				if minuteTS < oldest {
					// Incoming bucket is older than every retained minute; drop it rather than evicting newer data.
					return
				}
				delete(a.pending, oldest)
			}
		}
		byGroup = make(map[string]*bucketAgg)
		a.pending[minuteTS] = byGroup
	}
	agg := byGroup[groupName]
	if agg == nil {
		agg = &bucketAgg{}
		byGroup[groupName] = agg
	}
	agg.upDelta += upDelta
	agg.downDelta += downDelta
	if idleMS > agg.idleMSMax {
		agg.idleMSMax = idleMS
	}
	if dropped {
		agg.dropCount++
		if cliff != "" {
			agg.cliffCount++
		}
	}
	agg.addTail(tailNode)
	agg.gen++
}

func (a *activityStore) recordConnTick(id string, isAIHost, isTransport bool, openTS, now time.Time, upDelta, downDelta, idleMS int64, dropped bool, cliff string, chain []string) {
	tsSec := uint32(now.Unix())
	minuteTS := now.UTC().Truncate(time.Minute).Unix()
	cliffCode := encodeCliff(cliff)

	if cr := a.ensureConnRing(id, isAIHost, openTS, now, dropped); cr != nil {
		cr.push(connRingSlot{
			tsSec:     tsSec,
			upDelta:   satUint32(upDelta),
			downDelta: satUint32(downDelta),
			idleSec:   satUint16(idleMS / 1000),
			state:     pickActivityState(upDelta, downDelta, dropped),
			cliffCode: cliffCode,
		})
	}

	// Preserve the individual transport trace above for debugging, but
	// exclude it from application/group traffic rollups below.
	if isTransport {
		return
	}
	tailNode := ""
	if len(chain) > 0 {
		tailNode = chain[0]
	}
	tailID := a.internNode(tailNode)

	var dropInc, cliffInc uint8
	if dropped {
		dropInc = 1
		if cliff != "" {
			cliffInc = 1
		}
	}

	// Attribute to __all__ and every policy group hop (chain[1:]).
	// Stack-backed fast path avoids per-connection per-second map/slice allocations.
	var targetBuf [8]string
	targets := targetBuf[:1]
	targets[0] = AllGroupsKey
	var overflowSeen map[string]struct{}

	if len(chain) == 1 {
		// If Mihomo reports only a single hop, still attribute to it so single-hop groups show activity.
		g := strings.TrimSpace(chain[0])
		if g != "" && g != AllGroupsKey {
			targets = append(targets, g)
		}
	} else {
		for i := 1; i < len(chain); i++ {
			g := strings.TrimSpace(chain[i])
			if g == "" {
				continue
			}
			if overflowSeen != nil {
				if _, dup := overflowSeen[g]; dup {
					continue
				}
				overflowSeen[g] = struct{}{}
				targets = append(targets, g)
				continue
			}
			dup := false
			for _, existing := range targets {
				if existing == g {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			if len(targets) < len(targetBuf) {
				targets = append(targets, g)
				continue
			}
			overflowSeen = make(map[string]struct{}, len(targets)+len(chain))
			for _, existing := range targets {
				overflowSeen[existing] = struct{}{}
			}
			overflowSeen[g] = struct{}{}
			targets = append(targets, g)
		}
	}

	for _, g := range targets {
		if gr := a.getOrCreateGroup(g); gr != nil {
			gr.pushOrMerge(groupRingSlot{
				tsSec:      tsSec,
				upDelta:    satUint32(upDelta),
				downDelta:  satUint32(downDelta),
				idleSec:    satUint16(idleMS / 1000),
				tailNodeID: tailID,
				dropCount:  dropInc,
				cliffCount: cliffInc,
				state:      pickActivityState(upDelta, downDelta, dropped),
				cliffCode:  cliffCode,
			})
		}
		a.recordBucket(minuteTS, g, upDelta, downDelta, idleMS, dropped, cliff, tailNode)
	}
}

func (a *activityStore) snapshotBuckets(now time.Time, includeCurrent bool) []pendingBucketSnapshot {
	if len(a.pending) == 0 {
		return nil
	}
	cutoff := now.UTC().Truncate(time.Minute).Unix()
	keys := make([]int64, 0, len(a.pending))
	for k := range a.pending {
		if includeCurrent || k < cutoff {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	out := make([]pendingBucketSnapshot, 0, len(keys)*4)
	for _, minuteTS := range keys {
		bt := time.Unix(minuteTS, 0).UTC()
		byGroup := a.pending[minuteTS]
		for groupName, agg := range byGroup {
			var tails map[string]int
			if len(agg.tailCounts) > 0 {
				tails = make(map[string]int, len(agg.tailCounts))
				for k, v := range agg.tailCounts {
					tails[k] = v
				}
			}
			out = append(out, pendingBucketSnapshot{
				minuteTS: minuteTS,
				bucket: store.ActivityBucket{
					BucketTS:         bt,
					GroupName:        groupName,
					UpDelta:          agg.upDelta,
					DownDelta:        agg.downDelta,
					IdleMSMax:        agg.idleMSMax,
					DropCount:        agg.dropCount,
					CliffCount:       agg.cliffCount,
					DominantTailNode: agg.dominantTail(),
				},
				tailCounts: tails,
				hadGen:     agg.gen,
			})
		}
	}
	return out
}

func (a *activityStore) commitFlushedBuckets(snaps []pendingBucketSnapshot) {
	for _, snap := range snaps {
		byGroup := a.pending[snap.minuteTS]
		if byGroup == nil {
			continue
		}
		agg := byGroup[snap.bucket.GroupName]
		if agg == nil {
			continue
		}
		if agg.gen == snap.hadGen {
			delete(byGroup, snap.bucket.GroupName)
			if len(byGroup) == 0 {
				delete(a.pending, snap.minuteTS)
			}
			continue
		}
		// New data arrived while flushing; subtract only the flushed delta.
		agg.upDelta -= snap.bucket.UpDelta
		if agg.upDelta < 0 {
			agg.upDelta = 0
		}
		agg.downDelta -= snap.bucket.DownDelta
		if agg.downDelta < 0 {
			agg.downDelta = 0
		}
		agg.dropCount -= snap.bucket.DropCount
		if agg.dropCount < 0 {
			agg.dropCount = 0
		}
		agg.cliffCount -= snap.bucket.CliffCount
		if agg.cliffCount < 0 {
			agg.cliffCount = 0
		}
		if agg.idleMSMax <= snap.bucket.IdleMSMax {
			agg.idleMSMax = 0
		}
		for node, count := range snap.tailCounts {
			if cur, ok := agg.tailCounts[node]; ok {
				if cur <= count {
					delete(agg.tailCounts, node)
				} else {
					agg.tailCounts[node] = cur - count
				}
			}
		}
	}
}

func (a *activityStore) drainBuckets(now time.Time, includeCurrent bool) []store.ActivityBucket {
	if len(a.pending) == 0 {
		return nil
	}
	cutoff := now.UTC().Truncate(time.Minute).Unix()
	keys := make([]int64, 0, len(a.pending))
	for k := range a.pending {
		if includeCurrent || k < cutoff {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	out := make([]store.ActivityBucket, 0, len(keys)*4)
	for _, minuteTS := range keys {
		bt := time.Unix(minuteTS, 0).UTC()
		byGroup := a.pending[minuteTS]
		for groupName, agg := range byGroup {
			out = append(out, store.ActivityBucket{
				BucketTS:         bt,
				GroupName:        groupName,
				UpDelta:          agg.upDelta,
				DownDelta:        agg.downDelta,
				IdleMSMax:        agg.idleMSMax,
				DropCount:        agg.dropCount,
				CliffCount:       agg.cliffCount,
				DominantTailNode: agg.dominantTail(),
			})
		}
		delete(a.pending, minuteTS)
	}
	return out
}

func (a *activityStore) readGroup(groupName string, window time.Duration, now time.Time) ActivitySeries {
	if strings.TrimSpace(groupName) == "" {
		groupName = AllGroupsKey
	}
	if window <= 0 || window > ActivityRingSlots*time.Second {
		window = ActivityRingSlots * time.Second
	}
	start := now.UTC().Add(-window)
	startSec := uint32(start.Unix())

	series := ActivitySeries{
		Scope:       "group",
		ResolutionS: 1,
		Bucketed:    false,
		WindowStart: store.FormatTime(start),
		WindowEnd:   store.FormatTime(now.UTC()),
		Segments:    []ActivitySegment{},
	}

	gr := a.groups[groupName]
	if gr == nil || gr.count == 0 {
		return series
	}
	oldest := (gr.head - gr.count + ActivityRingSlots) % ActivityRingSlots
	for i := 0; i < gr.count; i++ {
		sl := gr.slots[(oldest+i)%ActivityRingSlots]
		if sl.tsSec < startSec {
			continue
		}
		idleMS := int64(sl.idleSec) * 1000
		if idleMS > series.MaxIdleMS {
			series.MaxIdleMS = idleMS
		}
		series.Segments = append(series.Segments, ActivitySegment{
			TS:          store.FormatTime(time.Unix(int64(sl.tsSec), 0).UTC()),
			State:       stateString(sl.state),
			UpDelta:     int64(sl.upDelta),
			DownDelta:   int64(sl.downDelta),
			IdleMS:      idleMS,
			DropCount:   int64(sl.dropCount),
			CliffCount:  int64(sl.cliffCount),
			CliffBucket: decodeCliff(sl.cliffCode),
			TailNode:    a.nodeName(sl.tailNodeID),
		})
	}
	return series
}

func (a *activityStore) readConn(connID string, window time.Duration, now time.Time) (ActivitySeries, bool) {
	if window <= 0 || window > ActivityRingSlots*time.Second {
		window = ActivityRingSlots * time.Second
	}
	start := now.UTC().Add(-window)
	startSec := uint32(start.Unix())

	cr := a.conns[connID]
	if cr == nil {
		return ActivitySeries{
			Scope:       "conn",
			ResolutionS: 1,
			Bucketed:    false,
			WindowStart: store.FormatTime(start),
			WindowEnd:   store.FormatTime(now.UTC()),
			Segments:    []ActivitySegment{},
		}, false
	}

	series := ActivitySeries{
		Scope:       "conn",
		ResolutionS: 1,
		Bucketed:    false,
		WindowStart: store.FormatTime(start),
		WindowEnd:   store.FormatTime(now.UTC()),
		Segments:    make([]ActivitySegment, 0, cr.count),
	}
	oldest := (cr.head - cr.count + ActivityRingSlots) % ActivityRingSlots
	for i := 0; i < cr.count; i++ {
		sl := cr.slots[(oldest+i)%ActivityRingSlots]
		if sl.tsSec < startSec {
			continue
		}
		idleMS := int64(sl.idleSec) * 1000
		if idleMS > series.MaxIdleMS {
			series.MaxIdleMS = idleMS
		}
		var dropCount, cliffCount int64
		if sl.state == ActivityStateDrop {
			dropCount = 1
			if sl.cliffCode != cliffNone {
				cliffCount = 1
			}
		}
		series.Segments = append(series.Segments, ActivitySegment{
			TS:          store.FormatTime(time.Unix(int64(sl.tsSec), 0).UTC()),
			State:       stateString(sl.state),
			UpDelta:     int64(sl.upDelta),
			DownDelta:   int64(sl.downDelta),
			IdleMS:      idleMS,
			DropCount:   dropCount,
			CliffCount:  cliffCount,
			CliffBucket: decodeCliff(sl.cliffCode),
		})
	}
	return series, true
}
