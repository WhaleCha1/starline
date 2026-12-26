package collector

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"starline/internal/logging"
	"starline/internal/redact"
	"starline/internal/store"
)

var (
	// Matches glog prefix: I1222 01:45:28.811431   16597 machine_generate.go:599] ...
	reGlogHeader = regexp.MustCompile(`^([IWEF])(\d{2})(\d{2})\s+(\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?\s+\d+\s+([^\s\]]+):\d+\]\s*(.*)$`)
	reLogFileYr  = regexp.MustCompile(`cli-(\d{4})(\d{2})(\d{2})_`)
	reURLHost    = regexp.MustCompile(`https?://([^/\s"':]+)`)
)

type fileCursor struct {
	offset int64
	lineNo int
}

// TailerConfig configures an optional read-only external log tailer.
type TailerConfig struct {
	Name        string
	Dir         string
	Glob        string
	SkipHosts   []string
	DefaultHost string
}

// AgyTailer performs strictly read-only tailing of configured external CLI log files,
// extracting retry and network timeout errors while skipping configured noise hosts.
type AgyTailer struct {
	name          string
	dir           string
	glob          string
	skipHosts     []string
	defaultHost   string
	store         *store.Store
	interval      time.Duration
	maxFiles      int
	maxBackfillKB int64

	mu      sync.RWMutex
	logs    *logging.Manager
	cursors map[string]*fileCursor
}

func NewAgyTailer(dir string, st *store.Store, interval time.Duration, maxFiles int, maxBackfillKB int64) *AgyTailer {
	return NewAgyTailerWithConfig(TailerConfig{
		Dir:  dir,
		Glob: "cli-*.log",
	}, st, interval, maxFiles, maxBackfillKB)
}

func NewAgyTailerWithConfig(cfg TailerConfig, st *store.Store, interval time.Duration, maxFiles int, maxBackfillKB int64) *AgyTailer {
	glob := strings.TrimSpace(cfg.Glob)
	if glob == "" {
		glob = "cli-*.log"
	}
	skips := make([]string, 0, len(cfg.SkipHosts))
	for _, s := range cfg.SkipHosts {
		if v := strings.ToLower(strings.TrimSpace(s)); v != "" {
			skips = append(skips, v)
		}
	}
	return &AgyTailer{
		name:          strings.TrimSpace(cfg.Name),
		dir:           strings.TrimSpace(cfg.Dir),
		glob:          glob,
		skipHosts:     skips,
		defaultHost:   strings.ToLower(strings.TrimSpace(cfg.DefaultHost)),
		store:         st,
		interval:      interval,
		maxFiles:      maxFiles,
		maxBackfillKB: maxBackfillKB,
		cursors:       make(map[string]*fileCursor),
	}
}

// SetLogger attaches the unified structured logger (optional).
func (a *AgyTailer) SetLogger(logs *logging.Manager) {
	a.mu.Lock()
	a.logs = logs
	a.mu.Unlock()
}

func (a *AgyTailer) emitLog(source, level, msg string, opts ...logging.Option) {
	a.mu.RLock()
	logs := a.logs
	a.mu.RUnlock()
	if logs != nil {
		logs.Emit(source, level, msg, opts...)
		return
	}
	log.Print(msg)
}

func (a *AgyTailer) Run(ctx context.Context) {
	if a.dir == "" {
		return
	}
	a.ScanOnce(ctx)
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.ScanOnce(ctx)
		}
	}
}

func (a *AgyTailer) ScanOnce(ctx context.Context) {
	if a.dir == "" {
		return
	}
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return
	}
	type logFile struct {
		path    string
		name    string
		modTime time.Time
	}
	files := make([]logFile, 0, len(entries))
	present := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		matched, err := filepath.Match(a.glob, name)
		if err != nil || !matched {
			continue
		}
		present[name] = struct{}{}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, logFile{
			path:    filepath.Join(a.dir, name),
			name:    name,
			modTime: info.ModTime(),
		})
	}
	a.mu.Lock()
	for name := range a.cursors {
		if _, ok := present[name]; !ok {
			delete(a.cursors, name)
		}
	}
	a.mu.Unlock()
	sort.Slice(files, func(i, j int) bool {
		// Sort by filename descending (cli-YYYYMMDD_HHMMSS.log) then mtime descending.
		if files[i].name != files[j].name {
			return files[i].name > files[j].name
		}
		return files[i].modTime.After(files[j].modTime)
	})
	if len(files) > a.maxFiles {
		files = files[:a.maxFiles]
	}

	type pendingCursor struct {
		fileName  string
		cur       fileCursor
		truncated bool
	}

	batch := make([]store.AgyEvent, 0)
	idleCursors := make([]pendingCursor, 0, len(files))
	eventCursors := make([]pendingCursor, 0, len(files))
	for _, lf := range files {
		evs, cur, truncated, err := a.readNewLines(lf.path, lf.name, lf.modTime)
		if err != nil {
			continue
		}
		pc := pendingCursor{fileName: lf.name, cur: cur, truncated: truncated}
		if len(evs) > 0 {
			batch = append(batch, evs...)
			eventCursors = append(eventCursors, pc)
		} else {
			idleCursors = append(idleCursors, pc)
		}
	}

	commitCursors := func(list []pendingCursor) {
		if len(list) == 0 {
			return
		}
		a.mu.Lock()
		for _, pc := range list {
			prev, ok := a.cursors[pc.fileName]
			if !ok || prev == nil || pc.truncated || pc.cur.offset > prev.offset || (pc.cur.offset == prev.offset && pc.cur.lineNo > prev.lineNo) {
				a.cursors[pc.fileName] = &fileCursor{offset: pc.cur.offset, lineNo: pc.cur.lineNo}
			}
		}
		a.mu.Unlock()
	}

	commitCursors(idleCursors)
	if len(batch) > 0 {
		if a.store != nil {
			if _, err := a.store.InsertAgyEvents(ctx, batch); err != nil {
				a.emitLog("collector", "error", fmt.Sprintf("store.InsertAgyEvents failed (%d rows); keeping cursors for retry: %v", len(batch), err))
				return
			}
		}
		commitCursors(eventCursors)
		for _, ev := range batch {
			lvl := "warn"
			if ev.Level == "E" || ev.Level == "F" {
				lvl = "error"
			}
			a.emitLog("agy", lvl, ev.Title+": "+ev.Detail,
				logging.WithFields(map[string]string{
					"host":        ev.Host,
					"source_file": ev.SourceFile,
					"line_no":     strconv.Itoa(ev.LineNo),
				}),
			)
		}
	}
}

func (a *AgyTailer) readNewLines(fullPath, fileName string, modTime time.Time) ([]store.AgyEvent, fileCursor, bool, error) {
	// Always open directly instead of trusting DirEntry size (Windows NTFS lags metadata on open logs).
	f, err := os.Open(fullPath)
	if err != nil {
		return nil, fileCursor{}, false, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, fileCursor{}, false, err
	}
	size := st.Size()
	a.mu.RLock()
	existing, seen := a.cursors[fileName]
	var cur fileCursor
	if seen && existing != nil {
		cur = *existing
	}
	a.mu.RUnlock()

	const (
		maxAgyLineBytes        = 256 * 1024       // 256 KiB cap prevents OOM on malformed lines
		maxPrefixCountFileSize = 64 * 1024 * 1024 // Avoid full linear scans on multi-GB logs
	)

	if !seen {
		// Bounded initial backfill for very large files.
		if a.maxBackfillKB > 0 && size > a.maxBackfillKB*1024 {
			seekTo := size - a.maxBackfillKB*1024
			if _, err := f.Seek(seekTo, io.SeekStart); err == nil {
				// Advance past partial line without unbounded buffering.
				r := bufio.NewReader(f)
				discarded, _ := discardLineBounded(r)
				cur.offset = seekTo + discarded
				// Estimate starting line number to keep unique key stable during session.
				if cur.lineNo == 0 {
					if cur.offset <= maxPrefixCountFileSize {
						cur.lineNo = countLinesBefore(fullPath, cur.offset)
					} else {
						cur.lineNo = anchorLineNoFromOffset(cur.offset)
					}
				}
			}
		}
	}

	truncated := seen && size < cur.offset
	if truncated {
		// File truncated/rotated.
		cur.offset = 0
		cur.lineNo = 0
	}
	if _, err := f.Seek(cur.offset, io.SeekStart); err != nil {
		return nil, fileCursor{}, false, err
	}

	reader := bufio.NewReader(f)
	events := make([]store.AgyEvent, 0)
	baseYear := yearFromLogFile(fileName, modTime)

	for {
		line, consumed, complete, err := readLineBounded(reader, maxAgyLineBytes)
		if consumed > 0 {
			// Only consume complete lines to avoid splitting an in-flight write.
			if !complete && err == io.EOF {
				break
			}
			cur.offset += consumed
			cur.lineNo++
			trimmed := string(bytes.TrimRight(line, "\r\n"))
			if ev, ok := ParseAgyLineWithOptions(fileName, cur.lineNo, trimmed, baseYear, time.Local, a.skipHosts, a.defaultHost); ok {
				events = append(events, ev)
			}
		}
		if err != nil {
			break
		}
	}
	return events, cur, truncated, nil
}

func discardLineBounded(r *bufio.Reader) (int64, error) {
	var total int64
	for {
		frag, err := r.ReadSlice('\n')
		total += int64(len(frag))
		if err == bufio.ErrBufferFull {
			continue
		}
		return total, err
	}
}

func readLineBounded(r *bufio.Reader, maxBytes int) (line []byte, consumed int64, complete bool, err error) {
	for {
		frag, readErr := r.ReadSlice('\n')
		consumed += int64(len(frag))
		if len(line) < maxBytes {
			remain := maxBytes - len(line)
			if len(frag) <= remain {
				line = append(line, frag...)
			} else {
				line = append(line, frag[:remain]...)
			}
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		complete = len(frag) > 0 && frag[len(frag)-1] == '\n'
		return line, consumed, complete, readErr
	}
}

func anchorLineNoFromOffset(offset int64) int {
	const maxAnchor = int64(1 << 30)
	v := offset / 128
	if v < 1 {
		return 1
	}
	if v > maxAnchor {
		return int(v%maxAnchor) + 1
	}
	return int(v)
}

// ParseAgyLine extracts relevant retry / network timeout events from a single CLI log line.
func ParseAgyLine(sourceFile string, lineNo int, line string, defaultYear int, loc *time.Location) (store.AgyEvent, bool) {
	return ParseAgyLineWithOptions(sourceFile, lineNo, line, defaultYear, loc, nil, "")
}

// ParseAgyLineWithOptions extracts retry / network timeout events while skipping any configured
// telemetry hosts and falling back to defaultHost when a machine_generate retry omits a URL.
func ParseAgyLineWithOptions(sourceFile string, lineNo int, line string, defaultYear int, loc *time.Location, skipHosts []string, defaultHost string) (store.AgyEvent, bool) {
	if line == "" {
		return store.AgyEvent{}, false
	}
	lower := strings.ToLower(line)
	for _, skip := range skipHosts {
		s := strings.ToLower(strings.TrimSpace(skip))
		if s != "" && strings.Contains(lower, s) {
			return store.AgyEvent{}, false
		}
	}

	isMachineRetry := strings.Contains(lower, "machine_generate.go") && (strings.Contains(lower, "retry") || strings.Contains(lower, "failed"))
	isUnexpectedEOF := strings.Contains(line, "unexpected EOF")
	isEOF := strings.Contains(line, "EOF")
	isTLS := strings.Contains(line, "TLS handshake timeout")
	isDeadline := strings.Contains(line, "context deadline exceeded")

	if !isMachineRetry && !isUnexpectedEOF && !isEOF && !isTLS && !isDeadline {
		return store.AgyEvent{}, false
	}

	ts := time.Now().UTC()
	level := "I"
	fileTag := ""
	msg := line
	if m := reGlogHeader.FindStringSubmatch(line); m != nil {
		level = m[1]
		month, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		hour, _ := strconv.Atoi(m[4])
		min, _ := strconv.Atoi(m[5])
		sec, _ := strconv.Atoi(m[6])
		nsec := 0
		if m[7] != "" {
			frac := m[7]
			if len(frac) > 9 {
				frac = frac[:9]
			}
			for len(frac) < 9 {
				frac += "0"
			}
			nsec, _ = strconv.Atoi(frac)
		}
		fileTag = m[8]
		msg = m[9]
		if loc == nil {
			loc = time.Local
		}
		yr := resolveGlogYear(sourceFile, defaultYear, month)
		ts = time.Date(yr, time.Month(month), day, hour, min, sec, nsec, loc).UTC()
	}

	// Skip benign EOF references outside error/retry lines (e.g. generic debug logs).
	if !isMachineRetry && !isUnexpectedEOF && !isTLS && !isDeadline {
		if level == "I" && !strings.Contains(lower, "failed") && !strings.Contains(lower, "error") {
			return store.AgyEvent{}, false
		}
	}

	host := extractHost(msg)
	if host == "" && strings.Contains(fileTag, "machine_generate") && defaultHost != "" {
		host = strings.ToLower(strings.TrimSpace(defaultHost))
	}

	title := "CLI 网络重试"
	switch {
	case isMachineRetry:
		title = "machine_generate.go 流重试"
	case isTLS:
		title = "TLS handshake timeout"
	case isDeadline:
		title = "context deadline exceeded"
	case isUnexpectedEOF:
		title = "unexpected EOF"
	case isEOF:
		title = "EOF 断流"
	}

	return store.AgyEvent{
		TS:         ts,
		SourceFile: sourceFile,
		LineNo:     lineNo,
		Level:      level,
		Kind:       "agy_retry",
		Host:       host,
		Title:      title,
		Detail:     redact.SanitizeLogLine(msg),
	}, true
}

func resolveGlogYear(fileName string, defaultYear, lineMonth int) int {
	if m := reLogFileYr.FindStringSubmatch(fileName); m != nil {
		if fileMonth, err := strconv.Atoi(m[2]); err == nil {
			if fileMonth == 12 && lineMonth == 1 {
				return defaultYear + 1
			}
			if fileMonth == 1 && lineMonth == 12 {
				return defaultYear - 1
			}
		}
	}
	return defaultYear
}

func extractHost(msg string) string {
	if m := reURLHost.FindStringSubmatch(msg); m != nil {
		if u, err := url.Parse("https://" + m[1]); err == nil && u.Hostname() != "" {
			return strings.ToLower(u.Hostname())
		}
		return strings.ToLower(m[1])
	}
	return ""
}

func yearFromLogFile(fileName string, modTime time.Time) int {
	if m := reLogFileYr.FindStringSubmatch(fileName); m != nil {
		if yr, err := strconv.Atoi(m[1]); err == nil && yr >= 2020 && yr <= 2100 {
			return yr
		}
	}
	if !modTime.IsZero() {
		return modTime.Year()
	}
	return time.Now().Year()
}

func countLinesBefore(path string, offset int64) int {
	if offset <= 0 {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	var buf [32 * 1024]byte
	var remaining = offset
	lines := 0
	for remaining > 0 {
		toRead := int64(len(buf))
		if remaining < toRead {
			toRead = remaining
		}
		n, err := f.Read(buf[:toRead])
		if n > 0 {
			lines += bytes.Count(buf[:n], []byte{'\n'})
			remaining -= int64(n)
		}
		if err != nil {
			break
		}
	}
	return lines
}
