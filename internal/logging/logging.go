package logging

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"

	"starline/internal/redact"
	"starline/internal/store"
)

const (
	RingBufferCapacity = 2000
	SubscriberBufSize  = 128
	MaxJSONLSizeMB     = 10
	MaxJSONLBackups    = 3
	StoreBatchSize     = 32
	StoreFlushInterval = 250 * time.Millisecond
	StoreFlushTimeout  = 2 * time.Second
	StoreCloseTimeout  = 3 * time.Second
)

// Entry is the unified structured log envelope emitted to ring buffer, SSE, JSONL, and SQLite.
type Entry struct {
	ID      int64             `json:"id"`
	TS      string            `json:"ts"`
	Source  string            `json:"source"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	TraceID string            `json:"trace_id,omitempty"`
	ConnID  string            `json:"conn_id,omitempty"`
	Group   string            `json:"group,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// LogFilter filters historical ring-buffer queries and live SSE subscriptions.
type LogFilter struct {
	Source  string
	Level   string
	Query   string
	ConnID  string
	Group   string
	SinceID int64
	Limit   int
}

// Option attaches optional correlation metadata to an Entry.
type Option func(*Entry)

func WithTraceID(id string) Option { return func(e *Entry) { e.TraceID = id } }
func WithConnID(id string) Option  { return func(e *Entry) { e.ConnID = id } }
func WithGroup(g string) Option    { return func(e *Entry) { e.Group = g } }
func WithFields(f map[string]string) Option {
	return func(e *Entry) {
		if len(f) == 0 {
			return
		}
		cp := make(map[string]string, len(f))
		for k, v := range f {
			cp[k] = v
		}
		e.Fields = cp
	}
}

type subscriber struct {
	ch      chan Entry
	filter  LogFilter
	dropped atomic.Uint64
	closed  atomic.Bool
}

// Manager coordinates slog JSONL rolling output, a 2000-entry ring buffer,
// a bounded non-blocking SSE broker, and optional async SQLite persistence.
type Manager struct {
	logDir   string
	levelVar *slog.LevelVar
	logger   *slog.Logger
	rotator  *lumberjack.Logger

	mu         sync.RWMutex
	ring       []Entry
	ringHead   int
	ringLen    int
	nextID     int64
	subs       map[*subscriber]struct{}
	subsClosed bool
	closed     bool

	writeMu       sync.RWMutex
	rotatorClosed atomic.Bool

	totalDropped atomic.Uint64

	storeClosing atomic.Bool
	storeCh      chan store.SystemLogRecord
	storeDone    chan struct{}
	storeOnce    sync.Once
	st           *store.Store
}

// NewManager initializes structured logging. If logDir is non-empty, writes redacted JSONL
// logs to <logDir>/starline.jsonl rotated at 10MB x 3 backups.
func NewManager(logDir, level string) (*Manager, error) {
	lvlVar := new(slog.LevelVar)
	lvl, err := parseSlogLevel(level)
	if err != nil {
		lvl = slog.LevelInfo
	}
	lvlVar.Set(lvl)

	var rotator *lumberjack.Logger
	writer := io.Discard
	if strings.TrimSpace(logDir) != "" {
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			return nil, fmt.Errorf("create log dir %s: %w", logDir, err)
		}
		rotator = &lumberjack.Logger{
			Filename:   filepath.Join(logDir, "starline.jsonl"),
			MaxSize:    MaxJSONLSizeMB,
			MaxBackups: MaxJSONLBackups,
			Compress:   false,
		}
		writer = rotator
	}

	handler := slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: lvlVar})
	m := &Manager{
		logDir:   logDir,
		levelVar: lvlVar,
		logger:   slog.New(handler),
		rotator:  rotator,
		ring:     make([]Entry, RingBufferCapacity),
		subs:     make(map[*subscriber]struct{}),
	}
	return m, nil
}

// AttachStore enables bounded async persistence of warn/error logs and system info lifecycle events.
func (m *Manager) AttachStore(st *store.Store) {
	if st == nil {
		return
	}
	m.attachStoreWriter(st, st.InsertSystemLogsBatch)
}

func (m *Manager) attachStoreWriter(st *store.Store, batchFn func(context.Context, []store.SystemLogRecord) error) {
	if batchFn == nil {
		return
	}
	m.storeOnce.Do(func() {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		ch := make(chan store.SystemLogRecord, 256)
		done := make(chan struct{})
		m.st = st
		m.storeCh = ch
		m.storeDone = done
		m.mu.Unlock()
		go m.runStoreWriter(ch, done, batchFn)
	})
}

func (m *Manager) runStoreWriter(storeCh <-chan store.SystemLogRecord, done chan struct{}, batchFn func(context.Context, []store.SystemLogRecord) error) {
	defer close(done)

	batch := make([]store.SystemLogRecord, 0, StoreBatchSize)
	timer := time.NewTimer(StoreFlushInterval)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()

	timerActive := false
	stopTimer := func() {
		if !timerActive {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timerActive = false
	}

	var (
		drainCtx    context.Context
		drainCancel context.CancelFunc
	)
	defer func() {
		if drainCancel != nil {
			drainCancel()
		}
	}()

	flush := func(closing bool) {
		if len(batch) == 0 {
			return
		}
		var (
			ctx    context.Context
			cancel context.CancelFunc
		)
		if closing || m.storeClosing.Load() {
			if drainCtx == nil {
				drainCtx, drainCancel = context.WithTimeout(context.Background(), StoreFlushTimeout)
			}
			ctx = drainCtx
		} else {
			ctx, cancel = context.WithTimeout(context.Background(), StoreFlushTimeout)
		}
		m.flushStoreBatch(ctx, batchFn, batch)
		if cancel != nil {
			cancel()
		}
		clear(batch)
		batch = batch[:0]
		stopTimer()
	}

	for {
		var timerCh <-chan time.Time
		if timerActive {
			timerCh = timer.C
		}
		select {
		case rec, ok := <-storeCh:
			if !ok {
				flush(true)
				return
			}
			batch = append(batch, rec)
			if len(batch) >= StoreBatchSize {
				flush(false)
			} else if !timerActive {
				timer.Reset(StoreFlushInterval)
				timerActive = true
			}
		case <-timerCh:
			timerActive = false
			flush(false)
		}
	}
}

func (m *Manager) flushStoreBatch(ctx context.Context, batchFn func(context.Context, []store.SystemLogRecord) error, batch []store.SystemLogRecord) {
	if err := batchFn(ctx, batch); err != nil {
		m.totalDropped.Add(uint64(len(batch)))
		if m.logger != nil {
			m.writeMu.RLock()
			if !m.rotatorClosed.Load() {
				m.logger.Error("persist system logs batch failed",
					slog.String("source", "logging"),
					slog.Int("batch_size", len(batch)),
					slog.String("error", redact.Text(err.Error())),
				)
			}
			m.writeMu.RUnlock()
		}
	}
}

func (m *Manager) LogDir() string {
	return m.logDir
}

func (m *Manager) Slog() *slog.Logger {
	return m.logger
}

func (m *Manager) Level() string {
	switch m.levelVar.Level() {
	case slog.LevelDebug:
		return "debug"
	case slog.LevelInfo:
		return "info"
	case slog.LevelWarn:
		return "warn"
	case slog.LevelError:
		return "error"
	default:
		if m.levelVar.Level() > slog.LevelError {
			return "silent"
		}
		return "info"
	}
}

func (m *Manager) SetLevel(level string) error {
	lvl, err := parseSlogLevel(level)
	if err != nil {
		return err
	}
	m.levelVar.Set(lvl)
	return nil
}

func parseSlogLevel(level string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info", "":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error", "err":
		return slog.LevelError, nil
	case "silent":
		return slog.LevelError + 8, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level: %q", level)
	}
}

func normalizeLevelString(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return "debug"
	case "warn", "warning":
		return "warn"
	case "error", "err":
		return "error"
	default:
		return "info"
	}
}

func levelRank(level string) int {
	switch normalizeLevelString(level) {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn":
		return 2
	case "error":
		return 3
	default:
		return 1
	}
}

// Emit redacts an entry, appends it to the ring buffer, fans out non-blockingly to SSE subscribers,
// writes eligible entries to the rolling JSONL file, and queues warn/error or system info entries for SQLite.
func (m *Manager) Emit(source, level, message string, opts ...Option) Entry {
	src := strings.ToLower(strings.TrimSpace(source))
	if src == "" {
		src = "system"
	}
	lvl := normalizeLevelString(level)

	e := Entry{
		TS:      time.Now().UTC().Format(store.TimeFormat),
		Source:  src,
		Level:   lvl,
		Message: message,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&e)
		}
	}

	// Mandatory redaction before any sink (ring buffer, SSE, JSONL, SQLite).
	e.Message = redact.Text(e.Message)
	e.TraceID = redact.Text(e.TraceID)
	e.Group = redact.Text(e.Group)
	if len(e.Fields) > 0 {
		cleanFields := make(map[string]string, len(e.Fields))
		for k, v := range e.Fields {
			cleanFields[k] = redact.Text(v)
		}
		e.Fields = cleanFields
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return e
	}
	m.nextID++
	e.ID = m.nextID

	m.ring[m.ringHead] = e
	m.ringHead = (m.ringHead + 1) % RingBufferCapacity
	if m.ringLen < RingBufferCapacity {
		m.ringLen++
	}

	for sub := range m.subs {
		if !matchesFilter(e, sub.filter) {
			continue
		}
		select {
		case sub.ch <- e:
		default:
			// Drop oldest frame so producers never block on slow SSE clients.
			select {
			case <-sub.ch:
				sub.dropped.Add(1)
				m.totalDropped.Add(1)
			default:
			}
			select {
			case sub.ch <- e:
			default:
				sub.dropped.Add(1)
				m.totalDropped.Add(1)
			}
		}
	}
	storeCh := m.storeCh
	m.mu.Unlock()

	// Write redacted entry to slog JSONL file if it satisfies active threshold or is audit/system warn+.
	slogLvl, _ := parseSlogLevel(lvl)
	if m.logger.Enabled(context.Background(), slogLvl) || src == "audit" {
		attrs := []slog.Attr{
			slog.Int64("id", e.ID),
			slog.String("source", e.Source),
		}
		if e.TraceID != "" {
			attrs = append(attrs, slog.String("trace_id", e.TraceID))
		}
		if e.ConnID != "" {
			attrs = append(attrs, slog.String("conn_id", e.ConnID))
		}
		if e.Group != "" {
			attrs = append(attrs, slog.String("group", e.Group))
		}
		for k, v := range e.Fields {
			key := safeSlogFieldKey(k)
			if key == "" {
				continue
			}
			attrs = append(attrs, slog.String(key, v))
		}
		m.writeMu.RLock()
		if !m.rotatorClosed.Load() {
			m.logger.LogAttrs(context.Background(), slogLvl, e.Message, attrs...)
		}
		m.writeMu.RUnlock()
	}

	// Persist ONLY warn/error entries and system lifecycle info events into SQLite.
	if storeCh != nil && shouldPersistSQLite(e.Source, e.Level) {
		fieldsJSON := "{}"
		if len(e.Fields) > 0 {
			if b, err := json.Marshal(e.Fields); err == nil {
				fieldsJSON = string(b)
			}
		}
		ts, _ := store.ParseTime(e.TS)
		rec := store.SystemLogRecord{
			TS:         ts,
			Source:     e.Source,
			Level:      e.Level,
			TraceID:    e.TraceID,
			ConnID:     e.ConnID,
			GroupName:  e.Group,
			Message:    e.Message,
			FieldsJSON: fieldsJSON,
		}
		m.mu.RLock()
		ch := m.storeCh
		if ch != nil {
			select {
			case ch <- rec:
			default:
				m.totalDropped.Add(1)
			}
		}
		m.mu.RUnlock()
	}

	return e
}

func safeSlogFieldKey(k string) string {
	trimmed := strings.TrimSpace(k)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "time", "level", "msg", "id", "source", "trace_id", "conn_id", "group":
		return "field_" + trimmed
	default:
		return trimmed
	}
}

func shouldPersistSQLite(source, level string) bool {
	if level == "warn" || level == "error" {
		return true
	}
	return source == "system" && level == "info"
}

func (m *Manager) Debug(source, msg string, opts ...Option) Entry {
	return m.Emit(source, "debug", msg, opts...)
}

func (m *Manager) Info(source, msg string, opts ...Option) Entry {
	return m.Emit(source, "info", msg, opts...)
}

func (m *Manager) Warn(source, msg string, opts ...Option) Entry {
	return m.Emit(source, "warn", msg, opts...)
}

func (m *Manager) Error(source, msg string, opts ...Option) Entry {
	return m.Emit(source, "error", msg, opts...)
}

// Query returns matching entries from the in-memory ring buffer in chronological ascending order.
func (m *Manager) Query(f LogFilter) []Entry {
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > RingBufferCapacity {
		limit = RingBufferCapacity
	}

	m.mu.RLock()
	out := make([]Entry, 0, min(limit, m.ringLen))
	// Walk newest-to-oldest, then reverse to ascending order.
	for i := 0; i < m.ringLen && len(out) < limit; i++ {
		idx := (m.ringHead - 1 - i + RingBufferCapacity) % RingBufferCapacity
		e := m.ring[idx]
		if f.SinceID > 0 && e.ID <= f.SinceID {
			break
		}
		if matchesFilter(e, f) {
			out = append(out, e)
		}
	}
	m.mu.RUnlock()

	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Subscribe registers a bounded non-blocking SSE subscriber channel (len=128).
// When the buffer fills, the oldest entry is dropped and droppedFn() increments.
func (m *Manager) Subscribe(f LogFilter) (<-chan Entry, func(), func() uint64) {
	sub := &subscriber{
		ch:     make(chan Entry, SubscriberBufSize),
		filter: f,
	}

	m.mu.Lock()
	if m.closed || m.subsClosed {
		close(sub.ch)
		sub.closed.Store(true)
	} else {
		m.subs[sub] = struct{}{}
	}
	m.mu.Unlock()

	unsub := func() {
		m.mu.Lock()
		if _, ok := m.subs[sub]; ok {
			delete(m.subs, sub)
			if sub.closed.CompareAndSwap(false, true) {
				close(sub.ch)
			}
		}
		m.mu.Unlock()
	}
	return sub.ch, unsub, sub.dropped.Load
}

// DroppedCount returns the total number of dropped log frames across SSE subscribers and SQLite queue.
func (m *Manager) DroppedCount() uint64 {
	return m.totalDropped.Load()
}

// CloseSubscribers disconnects all active SSE log subscribers and prevents new ones
// from attaching, while keeping the ring buffer, JSONL file, and SQLite writer active.
// Safe to call before http.Server.Shutdown so /api/logs/stream exits immediately.
func (m *Manager) CloseSubscribers() {
	m.mu.Lock()
	m.closeSubscribersLocked()
	m.mu.Unlock()
}

func (m *Manager) closeSubscribersLocked() {
	m.subsClosed = true
	for sub := range m.subs {
		delete(m.subs, sub)
		if sub.closed.CompareAndSwap(false, true) {
			close(sub.ch)
		}
	}
}

// Close closes all subscriber channels, drains async SQLite writes (bounded), and closes the JSONL rotator.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.closeSubscribersLocked()
	storeCh := m.storeCh
	storeDone := m.storeDone
	m.storeCh = nil
	rotator := m.rotator
	m.mu.Unlock()

	if storeCh != nil {
		m.storeClosing.Store(true)
		close(storeCh)
		timer := time.NewTimer(StoreCloseTimeout)
		select {
		case <-storeDone:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
	if rotator != nil {
		m.writeMu.Lock()
		m.rotatorClosed.Store(true)
		err := rotator.Close()
		m.writeMu.Unlock()
		return err
	}
	m.rotatorClosed.Store(true)
	return nil
}

func matchesFilter(e Entry, f LogFilter) bool {
	if src := strings.ToLower(strings.TrimSpace(f.Source)); src != "" && src != "all" {
		if e.Source != src {
			return false
		}
	}
	if lvl := strings.TrimSpace(f.Level); lvl != "" && !strings.EqualFold(lvl, "all") {
		if levelRank(e.Level) < levelRank(lvl) {
			return false
		}
	}
	if cid := strings.TrimSpace(f.ConnID); cid != "" && e.ConnID != cid {
		return false
	}
	if g := strings.TrimSpace(f.Group); g != "" && e.Group != g {
		return false
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		if !strings.Contains(strings.ToLower(e.Message), q) &&
			!strings.Contains(strings.ToLower(e.Group), q) &&
			!strings.Contains(strings.ToLower(e.Source), q) &&
			!strings.Contains(strings.ToLower(e.TraceID), q) {
			return false
		}
	}
	return true
}
