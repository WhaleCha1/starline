package collector

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"starline/internal/logging"
	"starline/internal/mihomo"
)

const (
	logStreamInitialBackoff = 1 * time.Second
	logStreamMaxBackoff     = 30 * time.Second
	logStreamStableReset    = 10 * time.Second
)

// LogStream mirrors Mihomo's /logs stream into internal/logging with exponential backoff reconnect.
// All lines enter the ring buffer and SSE broker; internal/logging persists ONLY warn/error to SQLite.
type LogStream struct {
	client *mihomo.Client
	logs   *logging.Manager
	level  atomic.Value // string
}

func NewLogStream(client *mihomo.Client, logs *logging.Manager, level string) *LogStream {
	ls := &LogStream{
		client: client,
		logs:   logs,
	}
	ls.level.Store(normalizeMihomoLogLevel(level))
	return ls
}

// SetLevel updates the mihomo /logs subscription level used on subsequent reconnects.
func (l *LogStream) SetLevel(level string) {
	if l == nil {
		return
	}
	l.level.Store(normalizeMihomoLogLevel(level))
}

// Level returns the currently configured mihomo /logs subscription level.
func (l *LogStream) Level() string {
	if l == nil {
		return "info"
	}
	if v, ok := l.level.Load().(string); ok && v != "" {
		return v
	}
	return "info"
}

func (l *LogStream) Run(ctx context.Context) {
	if l.client == nil || l.logs == nil {
		return
	}
	backoff := logStreamInitialBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		startedAt := time.Now()
		err := l.client.StreamLogs(ctx, l.Level(), func(line mihomo.LogLine) {
			l.logs.Emit("mihomo", mapMihomoLogLevel(line.Type), line.Payload)
		})
		if ctx.Err() != nil {
			return
		}
		if time.Since(startedAt) >= logStreamStableReset {
			backoff = logStreamInitialBackoff
		}
		if err != nil {
			l.logs.Warn("collector", "mihomo /logs stream disconnected; retrying: "+err.Error(),
				logging.WithFields(map[string]string{"backoff": backoff.String()}))
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > logStreamMaxBackoff {
			backoff = logStreamMaxBackoff
		}
	}
}

func mapMihomoLogLevel(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "debug":
		return "debug"
	case "warning", "warn":
		return "warn"
	case "error", "err":
		return "error"
	default:
		return "info"
	}
}

func normalizeMihomoLogLevel(lvl string) string {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return "debug"
	case "warning", "warn":
		return "warning"
	case "error", "err":
		return "error"
	case "silent":
		return "silent"
	default:
		return "info"
	}
}
