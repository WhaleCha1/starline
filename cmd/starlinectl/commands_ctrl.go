package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func newSwitchCmd(opts *cliOptions) *cobra.Command {
	var closeConns bool
	cmd := &cobra.Command{
		Use:   "switch <group> <target>",
		Short: "切换策略组成员",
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
				return opts.writeObj(map[string]any{
					"dry_run": true, "action": "switch", "group": group, "target": target,
					"group_type": groupType, "will_pin": willPin, "close_conns": closeConns,
				}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] PUT /api/proxies/%s -> %s (type=%s, will_pin=%v)\n", group, target, groupType, willPin)
					return nil
				})
			}
			if (willPin || closeConns) && !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "switching %s (will_pin=%v, close_conns=%v) requires --yes", group, willPin, closeConns)
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPut, "/api/proxies/"+url.PathEscape(group), nil, map[string]any{
				"target": target, "close_conns": closeConns,
			}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "switched %s: %s -> %s\n", apiclient.AsString(res, "group"), apiclient.AsString(res, "previous"), apiclient.AsString(res, "now"))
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
		Short: "解除策略组 fixed 锁定",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apiclient.ValidateArgsErr("expected single <group> argument")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			group := args[0]
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "unpin", "group": group}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] DELETE /api/proxies/%s/fixed\n", group)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodDelete, "/api/proxies/"+url.PathEscape(group)+"/fixed", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "unpinned %s (now=%s)\n", group, apiclient.AsString(res, "now"))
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
		Short: "延迟测试（gstatic_204 | cloudflare_204）",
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
			body := map[string]any{"preset": preset, "timeout_ms": timeoutMs}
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
				for _, it := range apiclient.AsSlice(res, "results") {
					if m, ok := it.(map[string]any); ok {
						if errMsg := apiclient.AsString(m, "error"); errMsg != "" {
							fmt.Fprintf(opts.out, "  %-28s err=%s\n", apiclient.AsString(m, "name"), errMsg)
						} else {
							fmt.Fprintf(opts.out, "  %-28s %dms\n", apiclient.AsString(m, "name"), apiclient.AsInt(m, "delay_ms"))
						}
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&preset, "preset", "gstatic_204", "delay URL preset")
	cmd.Flags().IntVar(&timeoutMs, "timeout-ms", 5000, "probe timeout ms")
	cmd.Flags().BoolVar(&forceGroup, "group", false, "treat target as a proxy group")
	cmd.Flags().BoolVar(&forceNode, "node", false, "treat target as a single node")
	return cmd
}

func newKillCmd(opts *cliOptions) *cobra.Command {
	var scope, value string
	cmd := &cobra.Command{
		Use:   "kill [<conn_id>]",
		Short: "关闭单条或批量连接",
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
			if len(args) == 1 {
				id := strings.TrimSpace(args[0])
				if opts.dryRun {
					return opts.writeObj(map[string]any{"dry_run": true, "action": "kill", "id": id}, func() error {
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
			scope = strings.ToLower(strings.TrimSpace(scope))
			if scope != "all" && strings.TrimSpace(value) == "" {
				return apiclient.ValidateArgsErr(fmt.Sprintf("--scope %s requires --value", scope))
			}
			if opts.dryRun {
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/connections/close", nil, map[string]any{"scope": scope, "value": value, "dry_run": true}, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					fmt.Fprintf(opts.out, "[dry-run] matched_count=%d\n", apiclient.AsInt(res, "matched_count"))
					return nil
				})
			}
			if !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "bulk close (scope=%s) requires --yes", scope)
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
				fmt.Fprintf(opts.out, "closed %d connection(s)\n", apiclient.AsInt(res, "closed_count"))
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "", "bulk close scope (host|group|process|all)")
	cmd.Flags().StringVar(&value, "value", "", "match value for scope")
	return cmd
}

func newProbeCmd(opts *cliOptions) *cobra.Command {
	var waitSec int
	var host string
	cmd := &cobra.Command{
		Use:   "probe",
		Short: "触发静默 HTTPS Keep-Alive 保活探针",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if waitSec < 10 || waitSec > 240 {
				return apiclient.ValidateArgsErr("--wait must be between 10 and 240")
			}
			body := map[string]any{"wait_seconds": waitSec, "target_host": strings.TrimSpace(host)}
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
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/probe/idle", nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "probe started: id=%v status=%s\n", res["id"], apiclient.AsString(res, "status"))
				return nil
			})
		},
	}
	cmd.Flags().IntVar(&waitSec, "wait", 75, "silent wait seconds (10..240)")
	cmd.Flags().StringVar(&host, "host", "www.gstatic.com", "target HTTPS host")
	return cmd
}

func newModeCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "mode <rule|global|direct>",
		Short: "切换运行模式（rule | global | direct）",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return apiclient.ValidateArgsErr("expected mode: rule | global | direct")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := strings.ToLower(strings.TrimSpace(args[0]))
			if mode != "rule" && mode != "global" && mode != "direct" {
				return apiclient.ValidateArgsErr(fmt.Sprintf("invalid mode %q (allowed: rule, global, direct)", args[0]))
			}
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "mode": mode}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] PUT /api/mode -> %s\n", mode)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPut, "/api/mode", nil, map[string]any{"mode": mode}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "mode: %s\n", apiclient.AsString(res, "mode"))
				return nil
			})
		},
	}
}
