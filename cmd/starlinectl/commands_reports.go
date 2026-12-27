package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

// Keep the client independent of daemon packages. JSON output preserves the
// full response, including fields introduced by a newer daemon.
func (o *cliOptions) readReport(cmd *cobra.Command, path string, q url.Values, out any, human func() error) error {
	window := strings.ToLower(strings.TrimSpace(o.window))
	if days, ok := strings.CutSuffix(window, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 || n > 365 {
			return apiclient.ValidateArgsErr("--window requires 1d to 365d or a positive duration up to 365 days")
		}
	} else if d, err := time.ParseDuration(window); err != nil || d <= 0 || d > 365*24*time.Hour {
		return apiclient.ValidateArgsErr("--window requires a positive duration up to 365 days")
	}
	q.Set("window", window)
	c, err := o.client()
	if err != nil {
		return err
	}
	_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, path, q, nil, out)
	if err != nil {
		return err
	}
	return o.writeJSONOr(raw, human)
}

type usageCounts struct {
	Up        int64 `json:"up_bytes"`
	Down      int64 `json:"down_bytes"`
	Closed    int64 `json:"closed_count"`
	Anomaly   int64 `json:"anomaly_drop_count"`
	Suspected int64 `json:"suspected_timeout_count"`
	Idle      int64 `json:"idle_recycle_count"`
}

func (c usageCounts) summary() string {
	return fmt.Sprintf("up=%s down=%s closed=%d anomaly=%d suspected_timeout=%d idle=%d",
		apiclient.FormatBytes(float64(c.Up)), apiclient.FormatBytes(float64(c.Down)), c.Closed, c.Anomaly, c.Suspected, c.Idle)
}

func newUsageCmd(opts *cliOptions) *cobra.Command {
	var by string
	var limit int
	cmd := &cobra.Command{
		Use:     "usage",
		Short:   "按应用、服务或策略组统计已结束连接的流量与断连情况",
		Example: "  starlinectl usage --by service --window 24h --json --compact",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if by != "app" && by != "service" && by != "group" {
				return apiclient.ValidateArgsErr("--by must be app, service or group")
			}
			if limit < 1 || limit > 100 {
				return apiclient.ValidateArgsErr("--limit must be between 1 and 100")
			}
			q := url.Values{"by": {by}, "limit": {strconv.Itoa(limit)}}
			var res struct {
				Window, By, Earliest, Scope string
				Total                       usageCounts
				Truncated                   bool
				Rows                        []struct {
					Key, Evidence string
					usageCounts
				}
			}
			return opts.readReport(cmd, "/api/usage", q, &res, func() error {
				fmt.Fprintf(opts.out, "usage: window=%s by=%s scope=%s earliest=%s truncated=%t\n", res.Window, res.By, res.Scope, res.Earliest, res.Truncated)
				if res.Total.Closed == 0 {
					fmt.Fprintln(opts.out, "No closed sessions observed in this window.")
					return nil
				}
				fmt.Fprintf(opts.out, "total (all rows): %s\n", res.Total.summary())
				if res.By == "service" {
					fmt.Fprintln(opts.out, "ai_client identifies an application only. Only exact_host confirms a service host.")
				}
				for _, row := range res.Rows {
					fmt.Fprintf(opts.out, "%q evidence=%s %s\n", row.Key, row.Evidence, row.summary())
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&by, "by", "app", "group closed sessions by app, service or group")
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum rows to display (1..100), totals include all rows")
	return cmd
}

func newDiagnosticReportCmd(opts *cliOptions, name, short string) *cobra.Command {
	return &cobra.Command{
		Use: name, Short: short, Args: cobra.NoArgs,
		Example: "  starlinectl diagnose " + name + " --window 24h --json --compact",
		RunE: func(cmd *cobra.Command, args []string) error {
			var res struct {
				usageCounts
				Window, Earliest string
				Connected        bool
				SystemProxy      string `json:"system_proxy"`
				TUN              bool   `json:"tun_enabled"`
				LivePaths        *struct {
					Groups      int `json:"groups"`
					Exits       int `json:"exits"`
					SharedExits int `json:"shared_exits"`
				} `json:"live_paths,omitempty"`
				Active            *int64 `json:"active_count"`
				Warnings          int64  `json:"warning_count"`
				Errors            int64  `json:"error_count"`
				LogsTruncated     bool   `json:"logs_truncated"`
				LogEarliest       string `json:"log_earliest"`
				LogDropped        uint64 `json:"log_dropped_count"`
				PatternsScope     string `json:"patterns_scope"`
				PatternsTruncated bool   `json:"patterns_truncated"`
				Patterns          []struct {
					Category, Source, Process string
					Count                     int64
					LastSeen                  string `json:"last_seen"`
				}
			}
			return opts.readReport(cmd, "/api/diagnostics/"+name, url.Values{}, &res, func() error {
				if name == "network" {
					active := "unavailable"
					if res.Active != nil {
						active = strconv.FormatInt(*res.Active, 10)
					}
					fmt.Fprintf(opts.out, "live: connected=%t system_proxy=%s tun=%t active=%s\n", res.Connected, res.SystemProxy, res.TUN, active)
					if p := res.LivePaths; p != nil {
						fmt.Fprintf(opts.out, "live paths: groups=%d exits=%d shared_exits=%d\n", p.Groups, p.Exits, p.SharedExits)
					}
				}
				fmt.Fprintf(opts.out, "sessions: window=%s earliest=%s %s\n", res.Window, res.Earliest, res.summary())
				fmt.Fprintf(opts.out, "logs: warnings=%d errors=%d earliest=%s truncated=%t lifetime_dropped=%d\n", res.Warnings, res.Errors, res.LogEarliest, res.LogsTruncated, res.LogDropped)
				fmt.Fprintf(opts.out, "patterns: scope=%s truncated=%t\n", res.PatternsScope, res.PatternsTruncated)
				for _, p := range res.Patterns {
					fmt.Fprintf(opts.out, "%s %s count=%d last_seen=%s", p.Source, p.Category, p.Count, p.LastSeen)
					if p.Process != "" {
						fmt.Fprintf(opts.out, " process=%q", p.Process)
					}
					fmt.Fprintln(opts.out)
				}
				return nil
			})
		},
	}
}
