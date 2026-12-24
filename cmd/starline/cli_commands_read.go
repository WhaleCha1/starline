package main

import (
	"encoding/json"
	"fmt"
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

func newStatusCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "查看守护进程、Mihomo 连接态与窗口关键指标",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			var health map[string]any
			if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/health", nil, nil, &health); err != nil {
				return err
			}
			q := url.Values{"window": {opts.window}}
			var overview map[string]any
			_, _, ovErr := c.DoJSON(ctx, http.MethodGet, "/api/overview", q, nil, &overview)
			var runtimeCfg map[string]any
			_, _, _ = c.DoJSON(ctx, http.MethodGet, "/api/config/runtime", nil, nil, &runtimeCfg)

			combined := map[string]any{
				"health": health,
			}
			if ovErr == nil && overview != nil {
				combined["overview"] = overview
			}
			if runtimeCfg != nil {
				combined["runtime"] = runtimeCfg
			}
			return opts.writeObj(combined, func() error {
				fmt.Fprintf(opts.out, "starline %s  mihomo=%v  samples=%d  uptime=%.0fs\n",
					apiclient.AsString(health, "version"),
					apiclient.AsBool(health, "mihomo_connected"),
					apiclient.AsInt(health, "sample_count"),
					func() float64 { f, _ := apiclient.AsFloat(health, "uptime_s"); return f }(),
				)
				if mode := apiclient.AsString(runtimeCfg, "mode"); mode != "" {
					fmt.Fprintf(opts.out, "mode: %s\n", mode)
				}
				if overview != nil {
					longMs, _ := apiclient.AsFloat(overview, "longest_ai_duration_ms")
					fmt.Fprintf(opts.out, "window %s: active=%d closed=%d cliff_drops=%d agy_retries=%d longest_ai=%s\n",
						apiclient.AsString(overview, "window"),
						apiclient.AsInt(overview, "active_count"),
						apiclient.AsInt(overview, "closed_count"),
						apiclient.AsInt(overview, "cliff_drop_count"),
						apiclient.AsInt(overview, "agy_retry_count"),
						apiclient.FormatDurationMs(longMs),
					)
					for _, item := range apiclient.AsSlice(overview, "current_chains") {
						if m, ok := item.(map[string]any); ok {
							fmt.Fprintf(opts.out, "  %-18s %s\n", apiclient.AsString(m, "group"), apiclient.JoinChain(apiclient.AsStringSlice(m, "chain"), " › "))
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
	// Strip scheme if accidentally provided.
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

func newRouteCmd(opts *cliOptions) *cobra.Command {
	var port, network string
	cmd := &cobra.Command{
		Use:   "route <domain[:port]>",
		Short: "确定性域名路由模拟（默认基于 live /rules，不发起 DNS）",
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
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/rules/match", q, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "target:     %s\n", target)
				if port != "" || network != "" {
					fmt.Fprintf(opts.out, "meta:       port=%s network=%s\n", port, network)
				}
				conf := apiclient.AsString(res, "confidence")
				exact := apiclient.AsBool(res, "exact")
				fmt.Fprintf(opts.out, "confidence: %s (exact=%v)\n", conf, exact)
				if m := apiclient.AsMap(res, "rule"); m != nil {
					fmt.Fprintf(opts.out, "rule:       #%d %s,%s -> %s\n",
						apiclient.AsInt(m, "index"), apiclient.AsString(m, "type"), apiclient.AsString(m, "payload"), apiclient.AsString(m, "proxy"))
				} else if m := apiclient.AsMap(res, "match"); m != nil {
					fmt.Fprintf(opts.out, "rule:       #%d %s,%s -> %s\n",
						apiclient.AsInt(m, "index"), apiclient.AsString(m, "type"), apiclient.AsString(m, "payload"), apiclient.AsString(m, "proxy"))
				}
				if chain := apiclient.AsStringSlice(res, "chain"); len(chain) > 0 {
					fmt.Fprintf(opts.out, "chain:      %s\n", apiclient.JoinChain(chain, " › "))
				}
				if skipped := apiclient.AsSlice(res, "prior_skipped_rules"); len(skipped) > 0 {
					fmt.Fprintf(opts.out, "prior_skipped_rules (%d):\n", len(skipped))
					for i, s := range skipped {
						if i >= 10 {
							fmt.Fprintf(opts.out, "  ... (%d more)\n", len(skipped)-i)
							break
						}
						if m, ok := s.(map[string]any); ok {
							fmt.Fprintf(opts.out, "  #%d %s (%s)\n", apiclient.AsInt(m, "index"), apiclient.AsString(m, "type"), apiclient.AsString(m, "reason"))
						} else {
							fmt.Fprintf(opts.out, "  %v\n", s)
						}
					}
				}
				if diff := apiclient.AsMap(res, "rule_diff"); diff != nil {
					fmt.Fprintf(opts.out, "live_vs_repo_rule_diff: live=%d repo=%d\n",
						apiclient.AsInt(diff, "live_count"), apiclient.AsInt(diff, "repo_count"))
				} else if n, ok := apiclient.AsFloat(res, "live_vs_repo_rule_diff"); ok && n > 0 {
					fmt.Fprintf(opts.out, "live_vs_repo_rule_diff: %.0f\n", n)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&port, "port", "", "target port override")
	cmd.Flags().StringVar(&network, "network", "tcp", "network protocol (tcp|udp)")
	return cmd
}

func newRoutingCmd(opts *cliOptions) *cobra.Command {
	var group, connID, date string
	cmd := &cobra.Command{
		Use:   "routing",
		Short: "查看实时路由流聚合详情（rationale、隔离态、候选与活动摘要）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{}
			if group != "" {
				q.Set("group", group)
			}
			if connID != "" {
				q.Set("conn_id", connID)
			}
			if opts.window != "" {
				q.Set("window", opts.window)
			}
			if date != "" {
				q.Set("date", date)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/routing", q, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "rationale: %s\n", apiclient.AsString(res, "rationale"))
				fmt.Fprintf(opts.out, "isolation: %s\n", apiclient.AsString(res, "isolation_status"))
				if g := apiclient.AsMap(res, "group"); g != nil {
					fmt.Fprintf(opts.out, "group:     %s (%s) now=%s fixed=%q diverged=%v store_selected=%v delay=%dms\n",
						apiclient.AsString(g, "name"), apiclient.AsString(g, "type"), apiclient.AsString(g, "now"),
						apiclient.AsString(g, "fixed"), apiclient.AsBool(g, "cache_diverged"), apiclient.AsBool(g, "store_selected"), apiclient.AsInt(g, "delay_ms"))
				}
				if act := apiclient.AsMap(res, "activity"); act != nil {
					idleMs, _ := apiclient.AsFloat(act, "max_idle_ms")
					fmt.Fprintf(opts.out, "activity:  scope=%s res=%ds bucketed=%v max_idle=%s segments=%d\n",
						apiclient.AsString(act, "scope"), apiclient.AsInt(act, "resolution_s"), apiclient.AsBool(act, "bucketed"),
						apiclient.FormatDurationMs(idleMs), len(apiclient.AsSlice(act, "segments")))
				}
				if cands := apiclient.AsSlice(res, "candidates"); len(cands) > 0 {
					fmt.Fprintf(opts.out, "candidates (%d):\n", len(cands))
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
							fmt.Fprintf(opts.out, "  %s %-26s alive=%-5v delay=%4dms >60s=%6s cliffs=%d\n",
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

func newDropsCmd(opts *cliOptions) *cobra.Command {
	var host, chain string
	var cliffOnly bool
	var limit int
	cmd := &cobra.Command{
		Use:   "drops",
		Short: "查询历史断开会话与悬崖断连（59s/89s/119s/179s）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{
				"window": {opts.window},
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
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/sessions", q, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				sessions := apiclient.AsSlice(res, "sessions")
				fmt.Fprintf(opts.out, "sessions: %d (window=%s, cliff_only=%v)\n", len(sessions), opts.window, cliffOnly)
				for _, it := range sessions {
					m, ok := it.(map[string]any)
					if !ok {
						continue
					}
					dur, _ := apiclient.AsFloat(m, "duration_ms")
					idle, _ := apiclient.AsFloat(m, "idle_before_close_ms")
					cliff := apiclient.AsString(m, "cliff_bucket")
					if cliff == "" {
						cliff = "-"
					}
					fmt.Fprintf(opts.out, "%s  %-4s  dur=%-7s idle=%-7s %-32s %s\n",
						apiclient.ShortTS(apiclient.AsString(m, "close_ts")),
						cliff,
						apiclient.FormatDurationMs(dur),
						apiclient.FormatDurationMs(idle),
						apiclient.AsString(m, "host"),
						apiclient.JoinChain(apiclient.AsStringSlice(m, "chain"), " › "),
					)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "filter by host substring")
	cmd.Flags().StringVar(&chain, "chain", "", "filter by proxy chain substring")
	cmd.Flags().BoolVar(&cliffOnly, "cliff-only", false, "only show cliff drop buckets")
	cmd.Flags().IntVar(&limit, "limit", 50, "maximum rows to return")
	return cmd
}

func newTimelineCmd(opts *cliOptions) *cobra.Command {
	var host string
	var limit int
	cmd := &cobra.Command{
		Use:   "timeline",
		Short: "查询关联时间轴（断连、agy 重试、策略组切换）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			q := url.Values{
				"window": {opts.window},
				"limit":  {strconv.Itoa(limit)},
			}
			if host != "" {
				q.Set("host", host)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/timeline", q, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				events := apiclient.AsSlice(res, "events")
				fmt.Fprintf(opts.out, "events: %d (window=%s)\n", len(events), opts.window)
				for _, it := range events {
					m, ok := it.(map[string]any)
					if !ok {
						continue
					}
					fmt.Fprintf(opts.out, "%s  [%-5s] %-12s %-28s %s\n",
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

func newActiveCmd(opts *cliOptions) *cobra.Command {
	var group, host string
	cmd := &cobra.Command{
		Use:   "active",
		Short: "查看当前活跃连接（按存活时长降序）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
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
			out := map[string]any{"connections": filtered, "count": len(filtered)}
			return opts.writeObj(out, func() error {
				fmt.Fprintf(opts.out, "active connections: %d\n", len(filtered))
				for _, it := range filtered {
					m := it.(map[string]any)
					dur, _ := apiclient.AsFloat(m, "duration_ms")
					idle, _ := apiclient.AsFloat(m, "idle_ms")
					up, _ := apiclient.AsFloat(m, "up_bytes")
					down, _ := apiclient.AsFloat(m, "down_bytes")
					fmt.Fprintf(opts.out, "%-10s dur=%-7s idle=%-7s up=%-8s down=%-8s %-30s %s\n",
						apiclient.TruncateID(apiclient.AsString(m, "id")),
						apiclient.FormatDurationMs(dur),
						apiclient.FormatDurationMs(idle),
						apiclient.FormatBytes(up),
						apiclient.FormatBytes(down),
						apiclient.AsString(m, "host"),
						apiclient.JoinChain(apiclient.AsStringSlice(m, "chain"), " › "),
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

func newLogsCmd(opts *cliOptions) *cobra.Command {
	var source, level, queryText, connID, group string
	var tail int
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs",
		Short: "查询或实时尾随统一结构化日志流（SSE）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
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
			if tail > 0 {
				q.Set("limit", strconv.Itoa(tail))
			}

			c, err := opts.client()
			if err != nil {
				return err
			}

			if !follow {
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/logs", q, nil, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					entries := apiclient.AsSlice(res, "entries")
					if entries == nil {
						entries = apiclient.AsSlice(res, "logs")
					}
					for _, it := range entries {
						if m, ok := it.(map[string]any); ok {
							printLogLine(opts, m)
						}
					}
					return nil
				})
			}

			// Follow mode uses SSE and exits cleanly on Ctrl+C.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			q.Del("limit")
			return c.StreamSSE(ctx, "/api/logs/stream", q, func(data []byte) error {
				if opts.jsonOut {
					fmt.Fprintf(opts.out, "%s\n", strings.TrimSpace(string(data)))
					return nil
				}
				var m map[string]any
				if err := json.Unmarshal(data, &m); err != nil {
					fmt.Fprintf(opts.out, "%s\n", string(data))
					return nil
				}
				printLogLine(opts, m)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&source, "source", "", "filter by source (collector|mihomo|system|probe|audit|agy)")
	cmd.Flags().StringVar(&level, "level", "", "minimum level (debug|info|warn|error)")
	cmd.Flags().StringVarP(&queryText, "query", "q", "", "keyword filter")
	cmd.Flags().StringVar(&connID, "conn", "", "filter by connection ID")
	cmd.Flags().StringVar(&group, "group", "", "filter by proxy group")
	cmd.Flags().IntVar(&tail, "tail", 100, "number of recent log entries")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "stream logs live via SSE")
	return cmd
}

func printLogLine(opts *cliOptions, m map[string]any) {
	ts := apiclient.ShortTS(apiclient.AsString(m, "ts"))
	lvl := strings.ToUpper(apiclient.AsString(m, "level"))
	src := apiclient.AsString(m, "source")
	msg := apiclient.AsString(m, "message")
	if g := apiclient.AsString(m, "group"); g != "" {
		fmt.Fprintf(opts.out, "%s [%-5s] %-9s [%s] %s\n", ts, lvl, src, g, msg)
		return
	}
	fmt.Fprintf(opts.out, "%s [%-5s] %-9s %s\n", ts, lvl, src, msg)
}
