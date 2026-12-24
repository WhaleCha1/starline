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

	mu       sync.RWMutex
	ring     []Entry
	ringHead int
	ringLen  int
	nextID   int64
	subs     map[*subscriber]struct{}
	closed   bool

	totalDropped atomic.Uint64

	storeCh   chan store.SystemLogRecord
	storeDone chan struct{}
	storeOnce sync.Once
	st        *store.Store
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
		if err := os.MkdirAll(logDir, 0o755); err != nil {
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
	m.storeOnce.Do(func() {
		m.st = st
		m.storeCh = make(chan store.SystemLogRecord, 256)
		m.storeDone = make(chan struct{})
		go m.runStoreWriter()
	})
}

func (m *Manager) runStoreWriter() {
	defer close(m.storeDone)
	for rec := range m.storeCh {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = m.st.InsertSystemLog(ctx, rec)
		cancel()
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
			attrs = append(attrs, slog.String(k, v))
		}
		m.logger.LogAttrs(context.Background(), slogLvl, e.Message, attrs...)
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
		select {
		case storeCh <- rec:
		default:
			m.totalDropped.Add(1)
		}
	}

	return e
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
	if m.closed {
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

// Close closes all subscriber channels, drains async SQLite writes, and closes the JSONL rotator.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	for sub := range m.subs {
		delete(m.subs, sub)
		if sub.closed.CompareAndSwap(false, true) {
			close(sub.ch)
		}
	}
	storeCh := m.storeCh
	m.storeCh = nil
	rotator := m.rotator
	m.mu.Unlock()

	if storeCh != nil {
		close(storeCh)
		<-m.storeDone
	}
	if rotator != nil {
		return rotator.Close()
	}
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
