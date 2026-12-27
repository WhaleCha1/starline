package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"starline/internal/cfgcheck"
	"starline/internal/logging"
	"starline/internal/redact"
	"starline/internal/rules"
)

func parseLogFilter(r *http.Request) logging.LogFilter {
	q := r.URL.Query()
	var sinceID int64
	if raw := strings.TrimSpace(q.Get("since_id")); raw != "" {
		sinceID, _ = strconv.ParseInt(raw, 10, 64)
	}
	limit := parseLimit(q.Get("limit"), 200, logging.RingBufferCapacity)
	return logging.LogFilter{
		Source:  strings.TrimSpace(q.Get("source")),
		Level:   strings.TrimSpace(q.Get("level")),
		Query:   strings.TrimSpace(q.Get("q")),
		ConnID:  strings.TrimSpace(q.Get("conn_id")),
		Group:   strings.TrimSpace(q.Get("group")),
		SinceID: sinceID,
		Limit:   limit,
	}
}

func toLogDTO(e logging.Entry) LogEnvelopeDTO {
	return LogEnvelopeDTO{
		ID:      e.ID,
		TS:      e.TS,
		Source:  e.Source,
		Level:   e.Level,
		Message: e.Message,
		TraceID: e.TraceID,
		ConnID:  e.ConnID,
		Group:   e.Group,
		Fields:  e.Fields,
	}
}

type logsPagedResponse struct {
	LogsResponse
	HasMore      bool  `json:"has_more"`
	NextBeforeID int64 `json:"next_before_id,omitempty"`
}

// GET /api/logs/summary
func (s *Server) handleLogSummary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for _, param := range []string{"limit", "before_id", "since_id"} {
		if q.Has(param) {
			writeError(w, http.StatusBadRequest, "log summaries do not support pagination")
			return
		}
	}
	window, span, err := parseWindowStrict(q.Get("window"), "24h", 24*time.Hour)
	if err != nil || (window != "1h" && window != "6h" && window != "24h" && window != "7d") {
		writeError(w, http.StatusBadRequest, "window must be 1h, 6h, 24h or 7d")
		return
	}
	bucket, step, err := parseWindowStrict(q.Get("bucket"), "1h", time.Hour)
	if err != nil || (bucket != "5m" && bucket != "1h" && bucket != "1d") {
		writeError(w, http.StatusBadRequest, "bucket must be 5m, 1h or 1d")
		return
	}
	filter := parseLogFilter(r)
	switch strings.ToLower(filter.Level) {
	case "", "all", "debug", "info", "warn", "warning", "error", "err":
	default:
		writeError(w, http.StatusBadRequest, "invalid log level")
		return
	}
	now := time.Now().UTC()
	result := struct {
		Window string `json:"window"`
		Bucket string `json:"bucket"`
		logging.Summary
	}{window, bucket, s.logs.Summarize(r.Context(), filter, now.Add(-span), now, step)}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

// GET /api/logs
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if s.logs == nil {
		writeJSON(w, http.StatusOK, LogsResponse{Logs: []LogEnvelopeDTO{}, DroppedCount: 0, Level: "info"})
		return
	}
	var beforeID int64
	if rawBefore := strings.TrimSpace(r.URL.Query().Get("before_id")); rawBefore != "" {
		v, err := strconv.ParseInt(rawBefore, 10, 64)
		if err != nil || v <= 0 {
			writeError(w, http.StatusBadRequest, "invalid before_id parameter (must be a positive integer)")
			return
		}
		beforeID = v
	}
	filter := parseLogFilter(r)
	if beforeID > 0 && filter.SinceID > 0 && beforeID <= filter.SinceID {
		writeError(w, http.StatusBadRequest, "before_id must be greater than since_id")
		return
	}
	if beforeID == 0 {
		entries := s.logs.Query(filter)
		out := make([]LogEnvelopeDTO, 0, len(entries))
		for _, e := range entries {
			out = append(out, toLogDTO(e))
		}
		writeJSON(w, http.StatusOK, LogsResponse{
			Logs:         out,
			DroppedCount: s.logs.DroppedCount(),
			Level:        s.logs.Level(),
		})
		return
	}

	limit := filter.Limit
	filter.Limit = logging.RingBufferCapacity
	all := s.logs.Query(filter)
	filtered := make([]logging.Entry, 0, len(all))
	for _, e := range all {
		if e.ID < beforeID {
			filtered = append(filtered, e)
		}
	}
	hasMore := false
	var nextBeforeID int64
	if len(filtered) > limit {
		hasMore = true
		filtered = filtered[len(filtered)-limit:]
		nextBeforeID = filtered[0].ID
	}
	out := make([]LogEnvelopeDTO, 0, len(filtered))
	for _, e := range filtered {
		out = append(out, toLogDTO(e))
	}
	writeJSON(w, http.StatusOK, logsPagedResponse{
		LogsResponse: LogsResponse{
			Logs:         out,
			DroppedCount: s.logs.DroppedCount(),
			Level:        s.logs.Level(),
		},
		HasMore:      hasMore,
		NextBeforeID: nextBeforeID,
	})
}

// GET /api/logs/stream (SSE, Flusher, 15s keepalive `: ping\n\n`, clean disconnect)
func (s *Server) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	if s.logs == nil {
		writeError(w, http.StatusServiceUnavailable, "log manager not configured")
		return
	}

	filter := parseLogFilter(r)
	if filter.SinceID <= 0 {
		if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
				filter.SinceID = id
			}
		}
	}

	// Subscribe BEFORE querying the ring buffer so concurrent logs cannot fall into a gap.
	ch, unsub, droppedFn := s.logs.Subscribe(filter)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)

	// Send initial comment so client detects live stream immediately.
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	var lastSentID int64
	if filter.SinceID > 0 {
		allLogs := s.logs.Query(logging.LogFilter{Limit: logging.RingBufferCapacity})
		if len(allLogs) == 0 {
			if err := writeSSEDropped(w, rc, map[string]any{
				"reason":   "stale_cursor",
				"since_id": filter.SinceID,
				"last_id":  int64(0),
			}); err != nil {
				return
			}
			flusher.Flush()
		} else {
			oldestID := allLogs[0].ID
			latestID := allLogs[len(allLogs)-1].ID
			if filter.SinceID > latestID {
				if err := writeSSEDropped(w, rc, map[string]any{
					"reason":   "stale_cursor",
					"since_id": filter.SinceID,
					"last_id":  latestID,
				}); err != nil {
					return
				}
				flusher.Flush()
				lastSentID = latestID
			} else {
				lastSentID = filter.SinceID
				if oldestID > 0 && oldestID-1 > filter.SinceID {
					if err := writeSSEDropped(w, rc, map[string]any{
						"reason":   "replay_gap",
						"since_id": filter.SinceID,
						"last_id":  latestID,
					}); err != nil {
						return
					}
					flusher.Flush()
				}
				replayFilter := filter
				replayFilter.Limit = logging.RingBufferCapacity
				for _, entry := range s.logs.Query(replayFilter) {
					if entry.ID <= lastSentID {
						continue
					}
					b, err := json.Marshal(toLogDTO(entry))
					if err != nil {
						continue
					}
					_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
					if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", entry.ID, b); err != nil {
						return
					}
					flusher.Flush()
					lastSentID = entry.ID
				}
				if latestID > lastSentID {
					lastSentID = latestID
				}
			}
		}
	}

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	var lastDropped uint64

	for {
		select {
		case <-r.Context().Done():
			return
		case entry, open := <-ch:
			if !open {
				return
			}
			if lastSentID > 0 && entry.ID <= lastSentID {
				continue
			}
			b, err := json.Marshal(toLogDTO(entry))
			if err != nil {
				continue
			}
			if d := droppedFn(); d > lastDropped {
				lastDropped = d
				if err := writeSSEDropped(w, rc, map[string]any{
					"reason":        "overflow",
					"dropped_count": d,
				}); err != nil {
					return
				}
			}
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", entry.ID, b); err != nil {
				return
			}
			flusher.Flush()
			if entry.ID > lastSentID {
				lastSentID = entry.ID
			}
		case <-keepalive.C:
			if d := droppedFn(); d > lastDropped {
				lastDropped = d
				if err := writeSSEDropped(w, rc, map[string]any{
					"reason":        "overflow",
					"dropped_count": d,
				}); err != nil {
					return
				}
			}
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// PUT /api/system/log-level
func (s *Server) handleSetLogLevel(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req SetLogLevelRequest
	if err := decodeJSONBody(w, r, 1024, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	lvl := normalizeAPILogLevel(req.Level)
	switch lvl {
	case "debug", "info", "warn", "error":
	default:
		writeError(w, http.StatusBadRequest, "invalid log level; must be debug, info, warn, or error")
		return
	}

	prev := ""
	if s.logs != nil {
		prev = s.logs.Level()
		if err := s.logs.SetLevel(lvl); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.SyncMihomo {
		if mc := s.mihomoClient(); mc != nil {
			if err := mc.PatchLogLevel(r.Context(), lvl); err != nil {
				s.writeAudit(r.Context(), r, "system.log_level", lvl, map[string]string{"level": prev}, nil, "err", started, err.Error())
				writeError(w, http.StatusBadGateway, redact.Text(err.Error()))
				return
			}
		}
		if s.setLogStreamLevelFn != nil {
			s.setLogStreamLevelFn(lvl)
		}
	}

	resp := SetLogLevelResponse{Level: lvl, SyncMihomo: req.SyncMihomo}
	s.writeAudit(r.Context(), r, "system.log_level", lvl, map[string]string{"level": prev}, resp, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/system/cleanup
func (s *Server) handleSystemCleanup(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req struct{}
	if err := decodeJSONBody(w, r, 1024, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	ctx := r.Context()
	rep, err := s.store.CleanupRetention(ctx, time.Now().UTC())
	if err != nil {
		s.writeAudit(ctx, r, "system.cleanup", "sqlite", nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
		return
	}
	_ = s.store.Checkpoint(ctx, "PASSIVE")
	total := rep.ConnSessions + rep.ActivityBuckets + rep.AgyEvents + rep.ProxyHealth + rep.SystemLogs + rep.ControlAudit + rep.IdleProbes
	deleted := SystemCleanupDeleted{
		ConnSessions:    rep.ConnSessions,
		ActivityBuckets: rep.ActivityBuckets,
		AgyEvents:       rep.AgyEvents,
		ProxyHealth:     rep.ProxyHealth,
		SystemLogs:      rep.SystemLogs,
		ControlAudit:    rep.ControlAudit,
		IdleProbes:      rep.IdleProbes,
	}
	auditID := s.writeAudit(ctx, r, "system.cleanup", "sqlite", nil, map[string]any{
		"deleted":       deleted,
		"total_deleted": total,
	}, "ok", started, "")
	writeJSON(w, http.StatusOK, SystemCleanupResponse{
		OK:           true,
		Deleted:      deleted,
		TotalDeleted: total,
		DBSizeBytes:  s.store.DBSizeBytes(),
		ElapsedMS:    time.Since(started).Milliseconds(),
		AuditID:      auditID,
	})
}

type configCheckErrorEnvelope struct {
	ConfigCheckResponse
	Error string `json:"error,omitempty"`
	Code  string `json:"code,omitempty"`
}

type configPublishErrorEnvelope struct {
	ConfigPublishResponse
	Error string `json:"error,omitempty"`
	Code  string `json:"code,omitempty"`
}

// POST /api/config/check
func (s *Server) handleConfigCheck(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.checker == nil {
		writeError(w, http.StatusServiceUnavailable, "config checker not configured")
		return
	}
	ctx := r.Context()
	res, err := s.checker.Check(ctx)
	if err != nil {
		var ce *cfgcheck.CooldownError
		if errors.As(err, &ce) {
			cooldownS := int(ce.RetryAfter.Seconds())
			if cooldownS < 1 {
				cooldownS = 1
			}
			dto := toConfigCheckDTO(ce.Cached, cooldownS)
			errMsg := redact.Text(ce.Error())
			if dto.ErrorSummary != "" {
				errMsg = dto.ErrorSummary
			}
			w.Header().Set("Retry-After", strconv.Itoa(cooldownS))
			writeJSON(w, http.StatusTooManyRequests, configCheckErrorEnvelope{
				ConfigCheckResponse: dto,
				Error:               errMsg,
				Code:                "cooldown",
			})
			return
		}
		s.writeAudit(ctx, r, "config.check", "repo", nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, redact.Text(err.Error()))
		return
	}

	dto := toConfigCheckDTO(res, 0)
	resultStr := "ok"
	if !dto.MihomoSyntaxOK || !dto.ValidatorOK || dto.FailCount > 0 {
		resultStr = "err"
	}
	s.writeAudit(ctx, r, "config.check", "repo", nil, map[string]any{
		"mihomo_syntax_ok": dto.MihomoSyntaxOK,
		"validator_ok":     dto.ValidatorOK,
		"pass_count":       dto.PassCount,
		"warn_count":       dto.WarnCount,
		"fail_count":       dto.FailCount,
	}, resultStr, started, dto.ErrorSummary)
	writeJSON(w, http.StatusOK, dto)
}

// POST /api/config/publish
func (s *Server) handleConfigPublish(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req ConfigPublishRequest
	if err := decodeJSONBody(w, r, 1024, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	if req.Confirm != "publish" {
		s.writeAudit(r.Context(), r, "config.publish", "remote_sub", req, nil, "err", started, "missing confirm=publish")
		writeError(w, http.StatusBadRequest, "publish requires confirm=\"publish\"")
		return
	}
	if s.checker == nil {
		writeError(w, http.StatusServiceUnavailable, "config checker not configured")
		return
	}

	skipFetch := true
	if req.SkipFetch != nil {
		skipFetch = *req.SkipFetch
	}

	ctx := r.Context()
	pubRes, err := s.checker.Publish(ctx, skipFetch)
	if err != nil {
		if errors.Is(err, cfgcheck.ErrUnsupported) {
			errMsg := redact.Text(err.Error())
			auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "err", started, err.Error())
			writeJSON(w, http.StatusNotImplemented, configPublishErrorEnvelope{
				ConfigPublishResponse: ConfigPublishResponse{
					OK:           false,
					AuditID:      auditID,
					ErrorSummary: errMsg,
				},
				Error: errMsg,
				Code:  "unsupported",
			})
			return
		}
		if errors.Is(err, cfgcheck.ErrCheckFailed) {
			errMsg := redact.Text(err.Error())
			auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "err", started, err.Error())
			writeJSON(w, http.StatusConflict, configPublishErrorEnvelope{
				ConfigPublishResponse: ConfigPublishResponse{
					OK:           false,
					HTTPStatus:   pubRes.HTTPStatus,
					Bytes:        pubRes.Bytes,
					RuleCount:    pubRes.RuleCount,
					AuditID:      auditID,
					ErrorSummary: errMsg,
				},
				Error: errMsg,
				Code:  "check_failed",
			})
			return
		}
		// Checker.Publish executes runCheck directly without cooldown gating; keep 429 out unless Publish gains cooldown checks.
		errSummary := redact.Text(pubRes.ErrorSummary)
		errMsg := errSummary
		if errMsg == "" {
			errMsg = redact.Text(err.Error())
		}
		auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "err", started, err.Error())
		writeJSON(w, http.StatusBadGateway, configPublishErrorEnvelope{
			ConfigPublishResponse: ConfigPublishResponse{
				OK:           false,
				HTTPStatus:   pubRes.HTTPStatus,
				Bytes:        pubRes.Bytes,
				RuleCount:    pubRes.RuleCount,
				AuditID:      auditID,
				ErrorSummary: errSummary,
			},
			Error: errMsg,
			Code:  "publish_failed",
		})
		return
	}

	auditID := s.writeAudit(ctx, r, "config.publish", "remote_sub", map[string]bool{"skip_fetch": skipFetch}, pubRes, "ok", started, "")
	writeJSON(w, http.StatusOK, ConfigPublishResponse{
		OK:         pubRes.OK,
		HTTPStatus: pubRes.HTTPStatus,
		Bytes:      pubRes.Bytes,
		RuleCount:  pubRes.RuleCount,
		AuditID:    auditID,
	})
}

func ruleDiffCount(d rules.RuleDiff) int {
	n := len(d.OnlyInLive) + len(d.OnlyInRepo)
	if n > 0 {
		return n
	}
	diff := d.LiveCount - d.RepoCount
	if diff < 0 {
		return -diff
	}
	return diff
}

func toConfigCheckDTO(res cfgcheck.CheckResult, cooldownS int) ConfigCheckResponse {
	invs := make([]InvariantDTO, 0, len(res.Invariants))
	for _, iv := range res.Invariants {
		invs = append(invs, InvariantDTO{
			ID:     iv.ID,
			Name:   iv.Title,
			Status: iv.Status,
			Detail: redact.Text(iv.Message),
		})
	}
	var diffs []ConfigDiffEntry
	if res.DiffSummary != nil {
		ds := res.DiffSummary
		for _, g := range ds.MissingInLive {
			diffs = append(diffs, ConfigDiffEntry{Section: "proxy-groups", Key: g, Change: "added", Summary: "仅存在于仓库配置，待发布至运行态"})
		}
		for _, g := range ds.ExtraInLive {
			diffs = append(diffs, ConfigDiffEntry{Section: "proxy-groups", Key: g, Change: "removed", Summary: "仅存在于运行态，仓库配置已移除"})
		}
		for _, msg := range ds.CacheDivergences {
			diffs = append(diffs, ConfigDiffEntry{Section: "store-selected", Key: "cache", Change: "modified", Summary: redact.Text(msg)})
		}
		if !ds.RuleDiff.InSync {
			diffs = append(diffs, ConfigDiffEntry{
				Section: "rules",
				Key:     "count",
				Change:  "modified",
				Summary: fmt.Sprintf("live=%d vs repo=%d", ds.RuleDiff.LiveCount, ds.RuleDiff.RepoCount),
			})
		}
	}
	rd := res.LiveVsRepoRuleDiff
	return ConfigCheckResponse{
		MihomoSyntaxOK:     res.MihomoSyntaxOK,
		ValidatorOK:        res.ValidatorOK,
		PassCount:          res.PassCount,
		WarnCount:          res.WarnCount,
		FailCount:          res.FailCount,
		Invariants:         invs,
		LiveVsRepoRuleDiff: ruleDiffCount(rd),
		RuleDiff:           &rd,
		DiffSummary:        diffs,
		CheckedAt:          res.CheckedAt,
		CooldownS:          cooldownS,
		ErrorSummary:       redact.Text(res.ErrorSummary),
	}
}

func normalizeAPILogLevel(lvl string) string {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return "debug"
	case "info":
		return "info"
	case "warn", "warning":
		return "warn"
	case "error", "err":
		return "error"
	default:
		return strings.ToLower(strings.TrimSpace(lvl))
	}
}
