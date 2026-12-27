package clicmds

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

// NewStatusCmd returns the shared `status` command.
func NewStatusCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use: "status",
		Short: pickStr(env.Compact,
			"查看守护进程、内核状态与观测窗口关键指标",
			"查看守护进程、Mihomo 连接态与窗口关键指标"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := env.client()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			var health map[string]any
			if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/health", nil, nil, &health); err != nil {
				return err
			}
			subErrs := make(map[string]string)
			q := url.Values{"window": {env.window()}}
			var overview map[string]any
			if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/overview", q, nil, &overview); err != nil {
				subErrs["overview"] = err.Error()
			}
			var runtimeCfg map[string]any
			if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/config/runtime", nil, nil, &runtimeCfg); err != nil {
				subErrs["runtime"] = err.Error()
			}

			combined := map[string]any{"health": health}
			if overview != nil {
				combined["overview"] = overview
			}
			if runtimeCfg != nil {
				combined["runtime"] = runtimeCfg
			}

			var kernelSt, sysproxySt map[string]any
			if env.Compact {
				if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/kernel/status", nil, nil, &kernelSt); err != nil {
					subErrs["kernel"] = err.Error()
				}
				if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/sysproxy", nil, nil, &sysproxySt); err != nil {
					subErrs["sysproxy"] = err.Error()
				}
				if kernelSt != nil {
					combined["kernel"] = kernelSt
				}
				if sysproxySt != nil {
					combined["sysproxy"] = sysproxySt
				}
			}
			if len(subErrs) > 0 {
				combined["errors"] = subErrs
			}

			return env.WriteObj(combined, func() error {
				out := env.out()
				uptime, _ := apiclient.AsFloat(health, "uptime_s")
				fmt.Fprintf(out, "starline %s  mihomo=%v  samples=%d  uptime=%.0fs\n",
					apiclient.AsString(health, "version"),
					apiclient.AsBool(health, "mihomo_connected"),
					apiclient.AsInt(health, "sample_count"),
					uptime,
				)
				for _, key := range []string{"overview", "runtime", "kernel", "sysproxy"} {
					if msg, ok := subErrs[key]; ok {
						fmt.Fprintf(env.errOut(), "warning: %s unavailable: %s\n", key, msg)
					}
				}
				if env.Compact {
					if kernelSt != nil {
						fmt.Fprintf(out, "kernel:   state=%s mode=%s connected=%v mixed_port=%d\n",
							apiclient.AsString(kernelSt, "state"), apiclient.AsString(kernelSt, "mode"),
							apiclient.AsBool(kernelSt, "connected"), apiclient.AsInt(kernelSt, "mixed_port"))
					}
					if sysproxySt != nil {
						fmt.Fprintf(out, "sysproxy: enabled=%v server=%s dirty=%v\n",
							apiclient.AsBool(sysproxySt, "enabled"), apiclient.AsString(sysproxySt, "server"), apiclient.AsBool(sysproxySt, "dirty"))
					}
					if mode := apiclient.AsString(runtimeCfg, "mode"); mode != "" {
						fmt.Fprintf(out, "mode:     %s\n", mode)
					}
					if overview != nil {
						longMs, _ := apiclient.AsFloat(overview, "longest_ai_duration_ms")
						fmt.Fprintf(out, "window %s: active=%d closed=%d anomaly_drops=%d suspected_timeout=%d longest_ai=%s\n",
							apiclient.AsString(overview, "window"),
							apiclient.AsInt(overview, "active_count"),
							apiclient.AsInt(overview, "closed_count"),
							apiclient.AsInt(overview, "anomaly_drop_count"),
							apiclient.AsInt(overview, "suspected_timeout_count"),
							apiclient.FormatDurationMs(longMs),
						)
					}
					return nil
				}

				if mode := apiclient.AsString(runtimeCfg, "mode"); mode != "" {
					fmt.Fprintf(out, "mode: %s\n", mode)
				}
				if overview != nil {
					longMs, _ := apiclient.AsFloat(overview, "longest_ai_duration_ms")
					fmt.Fprintf(out, "window %s: active=%d closed=%d cliff_drops=%d agy_retries=%d suspected_timeout=%d longest_ai=%s\n",
						apiclient.AsString(overview, "window"),
						apiclient.AsInt(overview, "active_count"),
						apiclient.AsInt(overview, "closed_count"),
						apiclient.AsInt(overview, "cliff_drop_count"),
						apiclient.AsInt(overview, "agy_retry_count"),
						apiclient.AsInt(overview, "suspected_timeout_count"),
						apiclient.FormatDurationMs(longMs),
					)
					for _, item := range apiclient.AsSlice(overview, "current_chains") {
						if m, ok := item.(map[string]any); ok {
							fmt.Fprintf(out, "  %-18s %s\n", apiclient.AsString(m, "group"), apiclient.JoinChain(apiclient.AsStringSlice(m, "chain"), env.chainSep()))
						}
					}
				}
				return nil
			})
		},
	}
}

func splitTargetPort(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			raw = u.Host
		}
	}
	if h, p, err := net.SplitHostPort(raw); err == nil {
		return h, p
	}
	return raw, ""
}

// NewRouteCmd returns the shared `route` command.
func NewRouteCmd(env *Env) *cobra.Command {
	var port, network string
	cmd := &cobra.Command{
		Use: "route <domain[:port]>",
		Short: pickStr(env.Compact,
			"确定性域名路由模拟（基于 live /rules）",
			"确定性域名路由模拟（默认基于 live /rules，不发起 DNS）"),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apiclient.ValidateArgsErr("expected single <domain[:port]> argument")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target, parsedPort := splitTargetPort(args[0])
			if port == "" && parsedPort != "" {
				port = parsedPort
			}
			if target == "" {
				return apiclient.ValidateArgsErr("empty target domain")
			}
			q := url.Values{"target": {target}}
			if port != "" {
				q.Set("port", port)
			}
			if network != "" {
				q.Set("network", network)
			}
			c, err := env.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/rules/match", q, nil, &res)
			if err != nil {
				return err
			}
			return env.WriteJSONOr(raw, func() error {
				out := env.out()
				fmt.Fprintf(out, "target:     %s\n", target)
				if !env.Compact && (port != "" || network != "") {
					fmt.Fprintf(out, "meta:       port=%s network=%s\n", port, network)
				}
				fmt.Fprintf(out, "confidence: %s (exact=%v)\n", apiclient.AsString(res, "confidence"), apiclient.AsBool(res, "exact"))
				if m := apiclient.AsMap(res, "rule"); m != nil {
					fmt.Fprintf(out, "rule:       #%d %s,%s -> %s\n",
						apiclient.AsInt(m, "index"), apiclient.AsString(m, "type"), apiclient.AsString(m, "payload"), apiclient.AsString(m, "proxy"))
				} else if !env.Compact {
					if m := apiclient.AsMap(res, "match"); m != nil {
						fmt.Fprintf(out, "rule:       #%d %s,%s -> %s\n",
							apiclient.AsInt(m, "index"), apiclient.AsString(m, "type"), apiclient.AsString(m, "payload"), apiclient.AsString(m, "proxy"))
					}
				}
				if chain := apiclient.AsStringSlice(res, "chain"); len(chain) > 0 {
					fmt.Fprintf(out, "chain:      %s\n", apiclient.JoinChain(chain, env.chainSep()))
				}
				if env.Compact {
					return nil
				}
				if skipped := apiclient.AsSlice(res, "prior_skipped_rules"); len(skipped) > 0 {
					fmt.Fprintf(out, "prior_skipped_rules (%d):\n", len(skipped))
					for i, s := range skipped {
						if i >= 10 {
							fmt.Fprintf(out, "  ... (%d more)\n", len(skipped)-i)
							break
						}
						if m, ok := s.(map[string]any); ok {
							fmt.Fprintf(out, "  #%d %s (%s)\n", apiclient.AsInt(m, "index"), apiclient.AsString(m, "type"), apiclient.AsString(m, "reason"))
						} else {
							fmt.Fprintf(out, "  %v\n", s)
						}
					}
				}
				if diff := apiclient.AsMap(res, "rule_diff"); diff != nil {
					fmt.Fprintf(out, "live_vs_repo_rule_diff: live=%d repo=%d\n",
						apiclient.AsInt(diff, "live_count"), apiclient.AsInt(diff, "repo_count"))
				} else if n, ok := apiclient.AsFloat(res, "live_vs_repo_rule_diff"); ok && n > 0 {
					fmt.Fprintf(out, "live_vs_repo_rule_diff: %.0f\n", n)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&port, "port", "", "target port override")
	cmd.Flags().StringVar(&network, "network", "tcp", "network protocol (tcp|udp)")
	return cmd
}

// NewRoutingCmd returns the shared `routing` command.
func NewRoutingCmd(env *Env) *cobra.Command {
	var group, connID, date string
	cmd := &cobra.Command{
		Use: "routing",
		Short: pickStr(env.Compact,
			"查看实时路由聚合详情",
			"查看实时路由流聚合详情（rationale、隔离态、候选与活动摘要）"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{}
			if group != "" {
				q.Set("group", group)
			}
			if connID != "" {
				q.Set("conn_id", connID)
			}
			if w := env.window(); w != "" {
				q.Set("window", w)
			}
			if date != "" {
				q.Set("date", date)
			}
			c, err := env.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/routing", q, nil, &res)
			if err != nil {
				return err
			}
			return env.WriteJSONOr(raw, func() error {
				out := env.out()
				fmt.Fprintf(out, "rationale: %s\n", apiclient.AsString(res, "rationale"))
				fmt.Fprintf(out, "isolation: %s\n", apiclient.AsString(res, "isolation_status"))
				if env.Compact {
					if g := apiclient.AsMap(res, "group"); g != nil {
						fmt.Fprintf(out, "group:     %s (%s) now=%s delay=%dms\n",
							apiclient.AsString(g, "name"), apiclient.AsString(g, "type"), apiclient.AsString(g, "now"), apiclient.AsInt(g, "delay_ms"))
					}
					return nil
				}
				if g := apiclient.AsMap(res, "group"); g != nil {
					fmt.Fprintf(out, "group:     %s (%s) now=%s fixed=%q diverged=%v store_selected=%v delay=%dms\n",
						apiclient.AsString(g, "name"), apiclient.AsString(g, "type"), apiclient.AsString(g, "now"),
						apiclient.AsString(g, "fixed"), apiclient.AsBool(g, "cache_diverged"), apiclient.AsBool(g, "store_selected"), apiclient.AsInt(g, "delay_ms"))
				}
				if act := apiclient.AsMap(res, "activity"); act != nil {
					idleMs, _ := apiclient.AsFloat(act, "max_idle_ms")
					fmt.Fprintf(out, "activity:  scope=%s res=%ds bucketed=%v max_idle=%s segments=%d\n",
						apiclient.AsString(act, "scope"), apiclient.AsInt(act, "resolution_s"), apiclient.AsBool(act, "bucketed"),
						apiclient.FormatDurationMs(idleMs), len(apiclient.AsSlice(act, "segments")))
				}
				if cands := apiclient.AsSlice(res, "candidates"); len(cands) > 0 {
					fmt.Fprintf(out, "candidates (%d):\n", len(cands))
					for _, it := range cands {
						if m, ok := it.(map[string]any); ok {
							mark := " "
							if apiclient.AsBool(m, "is_active") {
								mark = "*"
							}
							surv, hasSurv := apiclient.AsFloat(m, "over_60s_survival_pct")
							survStr := "-"
							if hasSurv {
								survStr = fmt.Sprintf("%.1f%%", surv)
							}
							fmt.Fprintf(out, "  %s %-26s alive=%-5v delay=%4dms >60s=%6s cliffs=%d\n",
								mark, apiclient.AsString(m, "name"), apiclient.AsBool(m, "alive"), apiclient.AsInt(m, "delay_ms"), survStr, apiclient.AsInt(m, "cliff_drops"))
						}
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&group, "group", "", "target proxy group name")
	cmd.Flags().StringVar(&connID, "conn", "", "active connection ID")
	cmd.Flags().StringVar(&date, "date", "", "replay date (YYYY-MM-DD)")
	return cmd
}

// NewDropsCmd returns the shared `drops` command.
func NewDropsCmd(env *Env) *cobra.Command {
	var host, chain string
	var cliffOnly bool
	var limit int
	cmd := &cobra.Command{
		Use: "drops",
		Short: pickStr(env.Compact,
			"查询历史断开会话与异常中断",
			"查询历史断开会话与悬崖断连（59s/89s/119s/179s）"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			window := env.window()
			q := url.Values{
				"window": {window},
				"limit":  {strconv.Itoa(limit)},
			}
			if host != "" {
				q.Set("host", host)
			}
			if chain != "" {
				q.Set("chain", chain)
			}
			if cliffOnly {
				q.Set("cliff_only", "1")
			}
			c, err := env.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/sessions", q, nil, &res)
			if err != nil {
				return err
			}
			return env.WriteJSONOr(raw, func() error {
				out := env.out()
				sessions := apiclient.AsSlice(res, "sessions")
				if env.Compact {
					fmt.Fprintf(out, "sessions: %d (window=%s, anomaly=%d, idle_recycle=%d, suspected_timeout=%d)\n",
						len(sessions), window, apiclient.AsInt(res, "anomaly_drop_count"), apiclient.AsInt(res, "idle_recycle_count"), apiclient.AsInt(res, "suspected_timeout_count"))
				} else {
					fmt.Fprintf(out, "sessions: %d (window=%s, cliff_only=%v)\n", len(sessions), window, cliffOnly)
				}
				for _, it := range sessions {
					m, ok := it.(map[string]any)
					if !ok {
						continue
					}
					dur, _ := apiclient.AsFloat(m, "duration_ms")
					idle, _ := apiclient.AsFloat(m, "idle_before_close_ms")
					if env.Compact {
						fmt.Fprintf(out, "%s  %-12s  dur=%-7s idle=%-7s %-30s %s\n",
							apiclient.ShortTS(apiclient.AsString(m, "close_ts")),
							apiclient.AsString(m, "close_reason"),
							apiclient.FormatDurationMs(dur),
							apiclient.FormatDurationMs(idle),
							apiclient.AsString(m, "host"),
							apiclient.JoinChain(apiclient.AsStringSlice(m, "chain"), env.chainSep()),
						)
						continue
					}
					cliff := apiclient.AsString(m, "cliff_bucket")
					if cliff == "" {
						cliff = "-"
					}
					fmt.Fprintf(out, "%s  %-4s  dur=%-7s idle=%-7s %-32s %s\n",
						apiclient.ShortTS(apiclient.AsString(m, "close_ts")),
						cliff,
						apiclient.FormatDurationMs(dur),
						apiclient.FormatDurationMs(idle),
						apiclient.AsString(m, "host"),
						apiclient.JoinChain(apiclient.AsStringSlice(m, "chain"), env.chainSep()),
					)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "filter by host substring")
	cmd.Flags().StringVar(&chain, "chain", "", "filter by proxy chain substring")
	cmd.Flags().BoolVar(&cliffOnly, "cliff-only", false, pickStr(env.Compact,
		"only show anomaly/cliff drops",
		"only show cliff drop buckets"))
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum rows to return")
	return cmd
}

// NewTimelineCmd returns the shared `timeline` command.
func NewTimelineCmd(env *Env) *cobra.Command {
	var host string
	var limit int
	cmd := &cobra.Command{
		Use: "timeline",
		Short: pickStr(env.Compact,
			"查询关联时间轴",
			"查询关联时间轴（断连、agy 重试、策略组切换）"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			window := env.window()
			q := url.Values{
				"window": {window},
				"limit":  {strconv.Itoa(limit)},
			}
			if host != "" {
				q.Set("host", host)
			}
			c, err := env.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/timeline", q, nil, &res)
			if err != nil {
				return err
			}
			return env.WriteJSONOr(raw, func() error {
				out := env.out()
				events := apiclient.AsSlice(res, "events")
				fmt.Fprintf(out, "events: %d (window=%s)\n", len(events), window)
				for _, it := range events {
					m, ok := it.(map[string]any)
					if !ok {
						continue
					}
					fmt.Fprintf(out, "%s  [%-5s] %-12s %-28s %s\n",
						apiclient.ShortTS(apiclient.AsString(m, "ts")),
						apiclient.AsString(m, "severity"),
						apiclient.AsString(m, "kind"),
						apiclient.AsString(m, "host"),
						apiclient.AsString(m, "title"),
					)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "filter by host substring")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum events to return")
	return cmd
}

// NewActiveCmd returns the shared `active` command.
func NewActiveCmd(env *Env) *cobra.Command {
	var group, host string
	cmd := &cobra.Command{
		Use: "active",
		Short: pickStr(env.Compact,
			"查看当前活跃连接",
			"查看当前活跃连接（按存活时长降序）"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := env.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, _, err = c.DoJSON(cmd.Context(), http.MethodGet, "/api/active", nil, nil, &res)
			if err != nil {
				return err
			}
			rawConns := apiclient.AsSlice(res, "connections")
			filtered := make([]any, 0, len(rawConns))
			hostFilter := strings.ToLower(strings.TrimSpace(host))
			groupFilter := strings.TrimSpace(group)
			for _, it := range rawConns {
				m, ok := it.(map[string]any)
				if !ok {
					continue
				}
				if hostFilter != "" && !strings.Contains(strings.ToLower(apiclient.AsString(m, "host")), hostFilter) {
					continue
				}
				if groupFilter != "" {
					matched := false
					for _, hop := range apiclient.AsStringSlice(m, "chain") {
						if strings.EqualFold(hop, groupFilter) || strings.Contains(hop, groupFilter) {
							matched = true
							break
						}
					}
					if !matched {
						continue
					}
				}
				filtered = append(filtered, m)
			}
			outObj := map[string]any{"connections": filtered, "count": len(filtered)}
			return env.WriteObj(outObj, func() error {
				out := env.out()
				fmt.Fprintf(out, "active connections: %d\n", len(filtered))
				for _, it := range filtered {
					m := it.(map[string]any)
					dur, _ := apiclient.AsFloat(m, "duration_ms")
					idle, _ := apiclient.AsFloat(m, "idle_ms")
					up, _ := apiclient.AsFloat(m, "up_bytes")
					down, _ := apiclient.AsFloat(m, "down_bytes")
					fmt.Fprintf(out, "%-10s dur=%-7s idle=%-7s up=%-8s down=%-8s %-30s %s\n",
						apiclient.TruncateID(apiclient.AsString(m, "id")),
						apiclient.FormatDurationMs(dur),
						apiclient.FormatDurationMs(idle),
						apiclient.FormatBytes(up),
						apiclient.FormatBytes(down),
						apiclient.AsString(m, "host"),
						apiclient.JoinChain(apiclient.AsStringSlice(m, "chain"), env.chainSep()),
					)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&group, "group", "", "filter by proxy group/chain hop")
	cmd.Flags().StringVar(&host, "host", "", "filter by host substring")
	return cmd
}

// NewLogsCmd returns the shared `logs` command.
func NewLogsCmd(env *Env) *cobra.Command {
	var source, level, queryText, connID, group, bucket string
	var tail int
	var beforeID int64
	var follow bool
	cmd := &cobra.Command{
		Use: "logs",
		Short: pickStr(env.Compact,
			"查询、按时间聚合或实时尾随结构化日志（SSE）",
			"查询、按时间聚合或实时尾随统一结构化日志流（SSE）"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			beforeSet := cmd.Flags().Changed("before-id")
			if beforeSet {
				if beforeID <= 0 {
					return apiclient.ValidateArgsErr("--before-id must be a positive integer")
				}
				if follow {
					return apiclient.ValidateArgsErr("--before-id cannot be combined with --follow")
				}
			}
			q := url.Values{}
			if source != "" {
				q.Set("source", source)
			}
			if level != "" {
				q.Set("level", level)
			}
			if queryText != "" {
				q.Set("q", queryText)
			}
			if connID != "" {
				q.Set("conn_id", connID)
			}
			if group != "" {
				q.Set("group", group)
			}
			if cmd.Flags().Changed("bucket") {
				if follow || beforeSet || cmd.Flags().Changed("tail") {
					return apiclient.ValidateArgsErr("--bucket cannot be combined with --follow, --before-id or --tail")
				}
				return runLogSummary(cmd, env, q, bucket)
			}
			if tail > 0 {
				q.Set("limit", strconv.Itoa(tail))
			}
			if beforeSet {
				q.Set("before_id", strconv.FormatInt(beforeID, 10))
			}

			c, err := env.client()
			if err != nil {
				return err
			}

			if !follow {
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/logs", q, nil, &res)
				if err != nil {
					return err
				}
				return env.WriteJSONOr(raw, func() error {
					firstKey, secondKey := "entries", "logs"
					if env.Compact {
						firstKey, secondKey = "logs", "entries"
					}
					entries := apiclient.AsSlice(res, firstKey)
					if entries == nil {
						entries = apiclient.AsSlice(res, secondKey)
					}
					for _, it := range entries {
						if m, ok := it.(map[string]any); ok {
							printLogLine(env, m)
						}
					}
					return nil
				})
			}

			// Follow mode uses SSE and exits cleanly on Ctrl+C.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			q.Del("limit")
			return c.StreamSSEEvents(ctx, "/api/logs/stream", q, func(ev apiclient.SSEEvent) error {
				out := env.out()
				if ev.Event == "dropped" {
					if env.isJSON() {
						return writeDroppedLogNDJSON(out, ev)
					}
					fmt.Fprintf(env.errOut(), "warning: logs dropped (%s)\n", compactJSONBytes(ev.Data))
					return nil
				}
				if len(bytes.TrimSpace(ev.Data)) == 0 {
					return nil
				}
				if env.isJSON() {
					fmt.Fprintf(out, "%s\n", compactJSONBytes(ev.Data))
					return nil
				}
				var m map[string]any
				if err := json.Unmarshal(ev.Data, &m); err != nil {
					fmt.Fprintf(out, "%s\n", string(ev.Data))
					return nil
				}
				printLogLine(env, m)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&source, "source", "", pickStr(env.Compact,
		"filter by source",
		"filter by source (collector|mihomo|system|probe|audit|agy)"))
	cmd.Flags().StringVar(&level, "level", "", "minimum level (debug|info|warn|error)")
	cmd.Flags().StringVarP(&queryText, "query", "q", "", "keyword filter")
	cmd.Flags().StringVar(&connID, "conn", "", "filter by connection ID")
	cmd.Flags().StringVar(&group, "group", "", "filter by proxy group")
	cmd.Flags().StringVar(&bucket, "bucket", "", "summarize logs by UTC interval (5m|1h|1d), source and level within --window (1h|6h|24h|7d)")
	cmd.Flags().IntVar(&tail, "tail", 100, "number of recent log entries")
	cmd.Flags().Int64Var(&beforeID, "before-id", 0, "fetch log entries strictly older than this log ID")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "stream logs live via SSE")
	return cmd
}

func runLogSummary(cmd *cobra.Command, env *Env, q url.Values, bucket string) error {
	switch bucket {
	case "5m", "1h", "1d":
	default:
		return apiclient.ValidateArgsErr("--bucket must be 5m, 1h or 1d")
	}
	switch env.window() {
	case "1h", "6h", "24h", "7d":
	default:
		return apiclient.ValidateArgsErr("logs --bucket requires --window 1h, 6h, 24h or 7d")
	}
	q.Set("bucket", bucket)
	q.Set("window", env.window())
	c, err := env.client()
	if err != nil {
		return err
	}
	var summary struct {
		Window, Bucket, Since, Until, Earliest string
		RetainedCount                          int `json:"retained_count"`
		Total                                  int
		Truncated                              bool
		DroppedCount                           uint64 `json:"dropped_count"`
		Buckets                                []struct {
			Start, Source, Level string
			Count                int
		}
	}
	_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/logs/summary", q, nil, &summary)
	if err != nil {
		return err
	}
	return env.WriteJSONOr(raw, func() error {
		out := env.out()
		if summary.Earliest == "" {
			summary.Earliest = "none"
		}
		fmt.Fprintf(out, "logs: window=%s bucket=%s total=%d truncated=%t\n", summary.Window, summary.Bucket, summary.Total, summary.Truncated)
		fmt.Fprintf(out, "since=%s until=%s earliest=%s retained_count=%d lifetime_dropped=%d\n", summary.Since, summary.Until, summary.Earliest, summary.RetainedCount, summary.DroppedCount)
		for _, row := range summary.Buckets {
			fmt.Fprintf(out, "%s [%-5s] %-9s %d\n", row.Start, strings.ToUpper(row.Level), row.Source, row.Count)
		}
		return nil
	})
}

func printLogLine(env *Env, m map[string]any) {
	out := env.out()
	ts := apiclient.ShortTS(apiclient.AsString(m, "ts"))
	lvl := strings.ToUpper(apiclient.AsString(m, "level"))
	src := apiclient.AsString(m, "source")
	msg := apiclient.AsString(m, "message")
	if g := apiclient.AsString(m, "group"); g != "" {
		fmt.Fprintf(out, "%s [%-5s] %-9s [%s] %s\n", ts, lvl, src, g, msg)
		return
	}
	fmt.Fprintf(out, "%s [%-5s] %-9s %s\n", ts, lvl, src, msg)
}

func compactJSONBytes(data []byte) string {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return strings.ReplaceAll(string(trimmed), "\n", " ")
	}
	return buf.String()
}

func writeDroppedLogNDJSON(out io.Writer, ev apiclient.SSEEvent) error {
	obj := map[string]any{
		"type": "dropped",
	}
	if ev.ID != "" {
		obj["id"] = ev.ID
	}
	if len(bytes.TrimSpace(ev.Data)) > 0 {
		var parsed any
		if err := json.Unmarshal(ev.Data, &parsed); err == nil {
			obj["data"] = parsed
		} else {
			obj["data"] = string(ev.Data)
		}
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", raw)
	return err
}
