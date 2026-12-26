package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"starline/internal/events"
)

func parseEventTypes(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseSinceIDUint64(r *http.Request) uint64 {
	if raw := strings.TrimSpace(r.URL.Query().Get("since_id")); raw != "" {
		if id, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return id
		}
	}
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if id, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return id
		}
	}
	return 0
}

func writeSSEEvent(w http.ResponseWriter, rc *http.ResponseController, ev events.Event) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return nil
	}
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Type, b)
	return err
}

func writeSSEDropped(w http.ResponseWriter, rc *http.ResponseController, payload map[string]any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = fmt.Fprintf(w, "event: dropped\ndata: %s\n\n", b)
	return err
}

// GET /api/events (SSE domain event stream with snapshot hydration, Last-Event-ID replay, and 15s keepalive)
func (s *Server) handleEventsStream(w http.ResponseWriter, r *http.Request) {
	if s.events == nil {
		writeError(w, http.StatusServiceUnavailable, "event bus not configured")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	types := parseEventTypes(r.URL.Query().Get("types"))
	sinceID := parseSinceIDUint64(r)

	// Subscribe BEFORE snapshot/replay so concurrent publishes cannot fall into a gap.
	sub, unsub := s.events.Subscribe(types...)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)

	snapID, snapPayload := s.events.Snapshot()
	if snapPayload == nil {
		snapPayload = map[string]any{}
	}

	if sinceID > 0 && sinceID > snapID {
		if err := writeSSEDropped(w, rc, map[string]any{
			"reason":   "stale_cursor",
			"since_id": sinceID,
			"last_id":  snapID,
		}); err != nil {
			return
		}
		flusher.Flush()
	} else if sinceID > 0 && sinceID < snapID {
		missed, gap := s.events.ReplaySince(sinceID, types...)
		if gap {
			if err := writeSSEDropped(w, rc, map[string]any{
				"reason":   "replay_gap",
				"since_id": sinceID,
				"last_id":  snapID,
			}); err != nil {
				return
			}
			flusher.Flush()
		}
		for _, ev := range missed {
			if ev.ID <= sinceID || ev.ID > snapID {
				continue
			}
			if err := writeSSEEvent(w, rc, ev); err != nil {
				return
			}
			flusher.Flush()
		}
	}

	snapEv := events.Event{
		ID:   snapID,
		Type: events.TypeSnapshot,
		TS:   time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Data: snapPayload,
	}
	if err := writeSSEEvent(w, rc, snapEv); err != nil {
		return
	}
	flusher.Flush()
	lastSentID := snapID

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-sub.C():
			if !open {
				return
			}
			if d := sub.TakeDropped(); d > 0 {
				if err := writeSSEDropped(w, rc, map[string]any{
					"reason":        "overflow",
					"dropped_count": d,
				}); err != nil {
					return
				}
				flusher.Flush()
			}
			if ev.ID <= lastSentID {
				continue
			}
			if err := writeSSEEvent(w, rc, ev); err != nil {
				return
			}
			flusher.Flush()
			lastSentID = ev.ID
		case <-keepalive.C:
			if d := sub.TakeDropped(); d > 0 {
				if err := writeSSEDropped(w, rc, map[string]any{
					"reason":        "overflow",
					"dropped_count": d,
				}); err != nil {
					return
				}
			}
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
