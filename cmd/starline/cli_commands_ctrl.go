package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func newSwitchCmd(opts *cliOptions) *cobra.Command {
	var closeConns bool
	cmd := &cobra.Command{
		Use:   "switch <group> <target>",
		Short: "切换策略组成员（Fallback/URLTest 或 --close-conns 需 --yes）",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 || strings.TrimSpace(args[0]) == "" || strings.TrimSpace(args[1]) == "" {
				return apiclient.ValidateArgsErr("expected <group> and <target> arguments")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			group, target := args[0], args[1]
			c, err := opts.client()
			if err != nil {
				return err
			}

			// Best-effort check to detect Fallback/URLTest fixed-lock behavior.
			groupType := ""
			var proxiesResp map[string]any
			if _, _, pErr := c.DoJSON(cmd.Context(), http.MethodGet, "/api/proxies", nil, nil, &proxiesResp); pErr == nil {
				for _, it := range apiclient.AsSlice(proxiesResp, "groups") {
					if m, ok := it.(map[string]any); ok && apiclient.AsString(m, "name") == group {
						groupType = apiclient.AsString(m, "type")
						break
					}
				}
			}

			willPin := strings.EqualFold(groupType, "Fallback") || strings.EqualFold(groupType, "URLTest")
			if opts.dryRun {
				preview := map[string]any{
					"dry_run":     true,
					"action":      "switch",
					"group":       group,
					"group_type":  groupType,
					"target":      target,
					"close_conns": closeConns,
					"will_pin":    willPin,
				}
				return opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] PUT /api/proxies/%s -> %s (type=%s, will_pin=%v, close_conns=%v)\n",
						group, target, groupType, willPin, closeConns)
					return nil
				})
			}

			if (willPin || closeConns) && !opts.yes {
				reason := fmt.Sprintf("switching %s", group)
				if willPin {
					reason += fmt.Sprintf(" (type=%s will write fixed lock and pause auto-failover)", groupType)
				}
				if closeConns {
					reason += " with --close-conns"
				}
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "%s requires --yes", reason)
			}

			path := "/api/proxies/" + url.PathEscape(group)
			body := map[string]any{
				"target":      target,
				"close_conns": closeConns,
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPut, path, nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "switched %s: %s -> %s (fixed=%q, closed_conns=%d, %dms)\n",
					apiclient.AsString(res, "group"), apiclient.AsString(res, "previous"), apiclient.AsString(res, "now"),
					apiclient.AsString(res, "fixed"), apiclient.AsInt(res, "closed_conns"), apiclient.AsInt(res, "elapsed_ms"))
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&closeConns, "close-conns", false, "close existing connections routed through this group")
	return cmd
}

func newUnpinCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "unpin <group>",
		Short: "解除策略组 fixed 锁定，恢复自动故障转移",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apiclient.ValidateArgsErr("expected single <group> argument")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			group := args[0]
			if opts.dryRun {
				preview := map[string]any{
					"dry_run": true,
					"action":  "unpin",
					"group":   group,
				}
				return opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] DELETE /api/proxies/%s/fixed\n", group)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			path := "/api/proxies/" + url.PathEscape(group) + "/fixed"
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodDelete, path, nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "unpinned %s (fixed=%q, now=%s)\n", group, apiclient.AsString(res, "fixed"), apiclient.AsString(res, "now"))
				return nil
			})
		},
	}
}

func newDelayCmd(opts *cliOptions) *cobra.Command {
	var preset string
	var timeoutMs int
	var forceGroup, forceNode bool
	cmd := &cobra.Command{
		Use:   "delay <group|node>",
		Short: "测延迟（仅允许白名单 preset：gstatic_204 | cloudflare_204）",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apiclient.ValidateArgsErr("expected single <group|node> argument")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target := args[0]
			if preset != "gstatic_204" && preset != "cloudflare_204" {
				return apiclient.ValidateArgsErr(fmt.Sprintf("invalid --preset %q (allowed: gstatic_204, cloudflare_204)", preset))
			}
			if forceGroup && forceNode {
				return apiclient.ValidateArgsErr("cannot specify both --group and --node")
			}
			if timeoutMs <= 0 || timeoutMs > 30000 {
				return apiclient.ValidateArgsErr("--timeout-ms must be between 1 and 30000")
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			isGroup := forceGroup
			if !forceGroup && !forceNode {
				var proxiesResp map[string]any
				if _, _, pErr := c.DoJSON(cmd.Context(), http.MethodGet, "/api/proxies", nil, nil, &proxiesResp); pErr == nil {
					for _, it := range apiclient.AsSlice(proxiesResp, "groups") {
						if m, ok := it.(map[string]any); ok && apiclient.AsString(m, "name") == target {
							isGroup = true
							break
						}
					}
				}
			}

			body := map[string]any{
				"preset":     preset,
				"timeout_ms": timeoutMs,
			}
			if isGroup {
				body["group"] = target
			} else {
				body["name"] = target
			}
			if opts.dryRun {
				body["dry_run"] = true
				return opts.writeObj(body, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/proxies/delay %v\n", body)
					return nil
				})
			}

			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/proxies/delay", nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "delay test (%s, %dms):\n", preset, apiclient.AsInt(res, "elapsed_ms"))
				if results := apiclient.AsMap(res, "results"); results != nil {
					for k, v := range results {
						fmt.Fprintf(opts.out, "  %-28s %v\n", k, v)
					}
				} else if list := apiclient.AsSlice(res, "results"); list != nil {
					for _, it := range list {
						if m, ok := it.(map[string]any); ok {
							if errMsg := apiclient.AsString(m, "error"); errMsg != "" {
								fmt.Fprintf(opts.out, "  %-28s err=%s\n", apiclient.AsString(m, "name"), errMsg)
							} else {
								fmt.Fprintf(opts.out, "  %-28s %dms\n", apiclient.AsString(m, "name"), apiclient.AsInt(m, "delay_ms"))
							}
						}
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&preset, "preset", "gstatic_204", "delay URL preset (gstatic_204|cloudflare_204)")
	cmd.Flags().IntVar(&timeoutMs, "timeout-ms", 5000, "per-node probe timeout in milliseconds")
	cmd.Flags().BoolVar(&forceGroup, "group", false, "treat argument as a proxy group")
	cmd.Flags().BoolVar(&forceNode, "node", false, "treat argument as a single proxy node")
	return cmd
}

func newKillCmd(opts *cliOptions) *cobra.Command {
	var scope, value string
	cmd := &cobra.Command{
		Use:   "kill [<conn_id>]",
		Short: "关闭单条连接或按 scope 批量关闭连接",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && scope != "" {
				return apiclient.ValidateArgsErr("specify either <conn_id> or --scope, not both")
			}
			if len(args) == 0 && scope == "" {
				return apiclient.ValidateArgsErr("expected <conn_id> or --scope <host|group|process|all>")
			}
			c, err := opts.client()
			if err != nil {
				return err
			}

			// Single connection close.
			if len(args) == 1 {
				id := strings.TrimSpace(args[0])
				if id == "" {
					return apiclient.ValidateArgsErr("empty connection ID")
				}
				if opts.dryRun {
					preview := map[string]any{"dry_run": true, "action": "kill", "id": id}
					return opts.writeObj(preview, func() error {
						fmt.Fprintf(opts.out, "[dry-run] DELETE /api/connections/%s\n", id)
						return nil
					})
				}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodDelete, "/api/connections/"+url.PathEscape(id), nil, nil, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					fmt.Fprintf(opts.out, "closed connection %s\n", id)
					return nil
				})
			}

			// Scoped bulk close.
			scope = strings.ToLower(strings.TrimSpace(scope))
			switch scope {
			case "host", "group", "process", "all":
			default:
				return apiclient.ValidateArgsErr(fmt.Sprintf("invalid --scope %q (allowed: host, group, process, all)", scope))
			}
			if scope != "all" && strings.TrimSpace(value) == "" {
				return apiclient.ValidateArgsErr(fmt.Sprintf("--scope %s requires --value", scope))
			}

			if opts.dryRun {
				body := map[string]any{"scope": scope, "value": value, "dry_run": true}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/connections/close", nil, body, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					fmt.Fprintf(opts.out, "[dry-run] scope=%s value=%q matched_count=%d\n", scope, value, apiclient.AsInt(res, "matched_count"))
					return nil
				})
			}

			if !opts.yes {
				if scope == "all" {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "bulk close with --scope all requires --yes")
				}
				// Preview match count so the operator knows exact blast radius.
				previewBody := map[string]any{"scope": scope, "value": value, "dry_run": true}
				var preview map[string]any
				if _, _, pErr := c.DoJSON(cmd.Context(), http.MethodPost, "/api/connections/close", nil, previewBody, &preview); pErr == nil {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "bulk close (scope=%s, value=%q) matches %d connection(s); re-run with --yes", scope, value, apiclient.AsInt(preview, "matched_count"))
				}
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "bulk close (scope=%s, value=%q) requires --yes", scope, value)
			}

			body := map[string]any{"scope": scope, "value": value}
			if scope == "all" {
				body["confirm"] = "close_all"
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/connections/close", nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "closed %d connection(s) (scope=%s, value=%q)\n", apiclient.AsInt(res, "closed_count"), scope, value)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "", "bulk close scope (host|group|process|all)")
	cmd.Flags().StringVar(&value, "value", "", "match value for host/group/process scope")
	return cmd
}

func newProbeCmd(opts *cliOptions) *cobra.Command {
	var waitSec int
	var host string
	var follow bool
	cmd := &cobra.Command{
		Use:   "probe",
		Short: "触发静默 HTTPS Keep-Alive 保活探针（经 127.0.0.1:7897）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if waitSec < 10 || waitSec > 240 {
				return apiclient.ValidateArgsErr("--wait must be between 10 and 240 seconds")
			}
			if strings.TrimSpace(host) == "" {
				return apiclient.ValidateArgsErr("--host cannot be empty")
			}
			body := map[string]any{
				"wait_seconds": waitSec,
				"target_host":  strings.TrimSpace(host),
			}
			if opts.dryRun {
				body["dry_run"] = true
				return opts.writeObj(body, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/probe/idle wait=%ds host=%s\n", waitSec, host)
					return nil
				})
			}

			c, err := opts.client()
			if err != nil {
				return err
			}
			var started map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/probe/idle", nil, body, &started)
			if err != nil {
				return err
			}
			if !follow {
				return opts.writeJSONOr(raw, func() error {
					fmt.Fprintf(opts.out, "probe started: id=%v status=%s wait=%ds host=%s\n",
						started["id"], apiclient.AsString(started, "status"), waitSec, host)
					return nil
				})
			}

			probeID := fmt.Sprint(started["id"])
			deadline := time.Now().Add(time.Duration(waitSec+30) * time.Second)
			if opts.timeout > time.Duration(waitSec+30)*time.Second {
				deadline = time.Now().Add(opts.timeout)
			}
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()

			for {
				var list map[string]any
				if _, _, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/probes", nil, nil, &list); err != nil {
					return err
				}
				for _, it := range apiclient.AsSlice(list, "probes") {
					m, ok := it.(map[string]any)
					if !ok || fmt.Sprint(m["id"]) != probeID {
						continue
					}
					status := apiclient.AsString(m, "status")
					if status != "running" {
						return opts.writeObj(m, func() error {
							fmt.Fprintf(opts.out, "probe %s finished: status=%s elapsed=%.1fs chain=%s detail=%s\n",
								probeID, status, func() float64 { f, _ := apiclient.AsFloat(m, "elapsed_s"); return f }(),
								apiclient.AsString(m, "proxy_chain"), apiclient.AsString(m, "detail"))
							return nil
						})
					}
				}
				if time.Now().After(deadline) {
					return apiclient.ExitErr(apiclient.ExitTimeout, "timed out waiting for probe %s to finish", probeID)
				}
				select {
				case <-cmd.Context().Done():
					return apiclient.ExitErr(apiclient.ExitTimeout, "interrupted waiting for probe %s", probeID)
				case <-ticker.C:
				}
			}
		},
	}
	cmd.Flags().IntVar(&waitSec, "wait", 75, "silent wait seconds (10..240)")
	cmd.Flags().StringVar(&host, "host", "www.gstatic.com", "target HTTPS host for probe")
	cmd.Flags().BoolVar(&follow, "follow", false, "wait until the probe finishes and print result")
	return cmd
}
