package clicmds

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func lookupProxyGroup(ctx context.Context, c *apiclient.Client, target string) (groupType string, found bool, err error) {
	var proxiesResp map[string]any
	if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/proxies", nil, nil, &proxiesResp); err != nil {
		return "", false, err
	}
	for _, it := range apiclient.AsSlice(proxiesResp, "groups") {
		if m, ok := it.(map[string]any); ok && apiclient.AsString(m, "name") == target {
			return apiclient.AsString(m, "type"), true, nil
		}
	}
	return "", false, nil
}

// NewSwitchCmd returns the shared `switch` command.
func NewSwitchCmd(env *Env) *cobra.Command {
	var closeConns bool
	cmd := &cobra.Command{
		Use: "switch <group> <target>",
		Short: pickStr(env.Compact,
			"切换策略组成员",
			"切换策略组成员（Fallback/URLTest 或 --close-conns 需 --yes）"),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 || strings.TrimSpace(args[0]) == "" || strings.TrimSpace(args[1]) == "" {
				return apiclient.ValidateArgsErr("expected <group> and <target> arguments")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			group, target := args[0], args[1]
			c, err := env.client()
			if err != nil {
				return err
			}

			// Fail closed on lookup error unless --yes explicitly bypasses the pin safety gate.
			groupType, _, lookupErr := lookupProxyGroup(cmd.Context(), c, group)
			if lookupErr != nil && (env.dryRun() || !env.yes()) {
				return lookupErr
			}
			willPin := strings.EqualFold(groupType, "Fallback") || strings.EqualFold(groupType, "URLTest")

			if env.dryRun() {
				preview := map[string]any{
					"dry_run":     true,
					"action":      "switch",
					"group":       group,
					"group_type":  groupType,
					"target":      target,
					"close_conns": closeConns,
					"will_pin":    willPin,
				}
				return env.WriteObj(preview, func() error {
					if env.Compact {
						fmt.Fprintf(env.out(), "[dry-run] PUT /api/proxies/%s -> %s (type=%s, will_pin=%v)\n",
							group, target, groupType, willPin)
						return nil
					}
					fmt.Fprintf(env.out(), "[dry-run] PUT /api/proxies/%s -> %s (type=%s, will_pin=%v, close_conns=%v)\n",
						group, target, groupType, willPin, closeConns)
					return nil
				})
			}

			if (willPin || closeConns) && !env.yes() {
				if env.Compact {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "switching %s (will_pin=%v, close_conns=%v) requires --yes", group, willPin, closeConns)
				}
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
			return env.WriteJSONOr(raw, func() error {
				if env.Compact {
					fmt.Fprintf(env.out(), "switched %s: %s -> %s\n",
						apiclient.AsString(res, "group"), apiclient.AsString(res, "previous"), apiclient.AsString(res, "now"))
					return nil
				}
				fmt.Fprintf(env.out(), "switched %s: %s -> %s (fixed=%q, closed_conns=%d, %dms)\n",
					apiclient.AsString(res, "group"), apiclient.AsString(res, "previous"), apiclient.AsString(res, "now"),
					apiclient.AsString(res, "fixed"), apiclient.AsInt(res, "closed_conns"), apiclient.AsInt(res, "elapsed_ms"))
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&closeConns, "close-conns", false, "close existing connections routed through this group")
	return cmd
}

// NewUnpinCmd returns the shared `unpin` command.
func NewUnpinCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use: "unpin <group>",
		Short: pickStr(env.Compact,
			"解除策略组 fixed 锁定",
			"解除策略组 fixed 锁定，恢复自动故障转移"),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apiclient.ValidateArgsErr("expected single <group> argument")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			group := args[0]
			if env.dryRun() {
				preview := map[string]any{
					"dry_run": true,
					"action":  "unpin",
					"group":   group,
				}
				return env.WriteObj(preview, func() error {
					fmt.Fprintf(env.out(), "[dry-run] DELETE /api/proxies/%s/fixed\n", group)
					return nil
				})
			}
			c, err := env.client()
			if err != nil {
				return err
			}
			path := "/api/proxies/" + url.PathEscape(group) + "/fixed"
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodDelete, path, nil, nil, &res)
			if err != nil {
				return err
			}
			return env.WriteJSONOr(raw, func() error {
				if env.Compact {
					fmt.Fprintf(env.out(), "unpinned %s (now=%s)\n", group, apiclient.AsString(res, "now"))
					return nil
				}
				fmt.Fprintf(env.out(), "unpinned %s (fixed=%q, now=%s)\n", group, apiclient.AsString(res, "fixed"), apiclient.AsString(res, "now"))
				return nil
			})
		},
	}
}

// NewDelayCmd returns the shared `delay` command.
func NewDelayCmd(env *Env) *cobra.Command {
	var preset string
	var timeoutMs int
	var forceGroup, forceNode bool
	cmd := &cobra.Command{
		Use: "delay <group|node>",
		Short: pickStr(env.Compact,
			"延迟测试（gstatic_204 | cloudflare_204）",
			"测延迟（仅允许白名单 preset：gstatic_204 | cloudflare_204）"),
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
			c, err := env.client()
			if err != nil {
				return err
			}
			isGroup := forceGroup
			if !forceGroup && !forceNode {
				_, isGroup, err = lookupProxyGroup(cmd.Context(), c, target)
				if err != nil {
					return err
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
			if env.dryRun() {
				body["dry_run"] = true
				return env.WriteObj(body, func() error {
					fmt.Fprintf(env.out(), "[dry-run] POST /api/proxies/delay %v\n", body)
					return nil
				})
			}

			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/proxies/delay", nil, body, &res)
			if err != nil {
				return err
			}
			return env.WriteJSONOr(raw, func() error {
				out := env.out()
				if !env.Compact {
					fmt.Fprintf(out, "delay test (%s, %dms):\n", preset, apiclient.AsInt(res, "elapsed_ms"))
					if results := apiclient.AsMap(res, "results"); results != nil {
						for k, v := range results {
							fmt.Fprintf(out, "  %-28s %v\n", k, v)
						}
						return nil
					}
				}
				for _, it := range apiclient.AsSlice(res, "results") {
					if m, ok := it.(map[string]any); ok {
						if errMsg := apiclient.AsString(m, "error"); errMsg != "" {
							fmt.Fprintf(out, "  %-28s err=%s\n", apiclient.AsString(m, "name"), errMsg)
						} else {
							fmt.Fprintf(out, "  %-28s %dms\n", apiclient.AsString(m, "name"), apiclient.AsInt(m, "delay_ms"))
						}
					}
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&preset, "preset", "gstatic_204", pickStr(env.Compact,
		"delay URL preset",
		"delay URL preset (gstatic_204|cloudflare_204)"))
	cmd.Flags().IntVar(&timeoutMs, "timeout-ms", 5000, pickStr(env.Compact,
		"probe timeout ms",
		"per-node probe timeout in milliseconds"))
	cmd.Flags().BoolVar(&forceGroup, "group", false, pickStr(env.Compact,
		"treat target as a proxy group",
		"treat argument as a proxy group"))
	cmd.Flags().BoolVar(&forceNode, "node", false, pickStr(env.Compact,
		"treat target as a single node",
		"treat argument as a single proxy node"))
	return cmd
}

// NewKillCmd returns the shared `kill` command.
func NewKillCmd(env *Env) *cobra.Command {
	var scope, value string
	cmd := &cobra.Command{
		Use: "kill [<conn_id>]",
		Short: pickStr(env.Compact,
			"关闭单条或批量连接",
			"关闭单条连接或按 scope 批量关闭连接"),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && scope != "" {
				return apiclient.ValidateArgsErr("specify either <conn_id> or --scope, not both")
			}
			if len(args) == 0 && scope == "" {
				return apiclient.ValidateArgsErr("expected <conn_id> or --scope <host|group|process|all>")
			}
			c, err := env.client()
			if err != nil {
				return err
			}

			// Single connection close.
			if len(args) == 1 {
				id := strings.TrimSpace(args[0])
				if id == "" {
					return apiclient.ValidateArgsErr("empty connection ID")
				}
				if env.dryRun() {
					preview := map[string]any{"dry_run": true, "action": "kill", "id": id}
					return env.WriteObj(preview, func() error {
						fmt.Fprintf(env.out(), "[dry-run] DELETE /api/connections/%s\n", id)
						return nil
					})
				}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodDelete, "/api/connections/"+url.PathEscape(id), nil, nil, &res)
				if err != nil {
					return err
				}
				return env.WriteJSONOr(raw, func() error {
					fmt.Fprintf(env.out(), "closed connection %s\n", id)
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

			if env.dryRun() {
				body := map[string]any{"scope": scope, "value": value, "dry_run": true}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/connections/close", nil, body, &res)
				if err != nil {
					return err
				}
				return env.WriteJSONOr(raw, func() error {
					matched := apiclient.AsInt(res, "matched_count")
					if env.Compact {
						fmt.Fprintf(env.out(), "[dry-run] matched_count=%d\n", matched)
					} else {
						fmt.Fprintf(env.out(), "[dry-run] scope=%s value=%q matched_count=%d\n", scope, value, matched)
					}
					if scope == "group" && matched == 0 {
						printGroupMatchHint(cmd.Context(), env, c, value)
					}
					return nil
				})
			}

			if !env.yes() {
				if env.Compact {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "bulk close (scope=%s) requires --yes", scope)
				}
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
			return env.WriteJSONOr(raw, func() error {
				closed := apiclient.AsInt(res, "closed_count")
				if env.Compact {
					fmt.Fprintf(env.out(), "closed %d connection(s)\n", closed)
				} else {
					fmt.Fprintf(env.out(), "closed %d connection(s) (scope=%s, value=%q)\n", closed, scope, value)
				}
				if scope == "group" && closed == 0 {
					printGroupMatchHint(cmd.Context(), env, c, value)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&scope, "scope", "", "bulk close scope (host|group|process|all)")
	cmd.Flags().StringVar(&value, "value", "", pickStr(env.Compact,
		"match value (exact case-sensitive chain hop for group; substring for host/process)",
		"match value (exact case-sensitive chain hop for group; case-insensitive substring for host/process)"))
	return cmd
}

func printGroupMatchHint(ctx context.Context, env *Env, c *apiclient.Client, target string) {
	needle := strings.ToLower(strings.TrimSpace(target))
	if needle == "" {
		return
	}
	var activeResp map[string]any
	if _, _, err := c.DoJSON(ctx, http.MethodGet, "/api/active", nil, nil, &activeResp); err != nil {
		return
	}
	seen := make(map[string]struct{})
	var suggestions []string
	for _, it := range apiclient.AsSlice(activeResp, "connections") {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		for _, hop := range apiclient.AsStringSlice(m, "chain") {
			if hop == target || !strings.Contains(strings.ToLower(hop), needle) {
				continue
			}
			if _, exists := seen[hop]; !exists {
				seen[hop] = struct{}{}
				suggestions = append(suggestions, hop)
			}
		}
	}
	if len(suggestions) == 0 {
		return
	}
	sort.Strings(suggestions)
	if len(suggestions) > 5 {
		suggestions = suggestions[:5]
	}
	fmt.Fprintf(env.errOut(), "hint: --scope group requires exact case-sensitive chain hop match (unlike active --group); similar active hops: %s\n", strings.Join(suggestions, ", "))
}

// NewProbeCmd returns the shared `probe` command.
func NewProbeCmd(env *Env) *cobra.Command {
	var waitSec int
	var host string
	var follow bool
	cmd := &cobra.Command{
		Use: "probe",
		Short: pickStr(env.Compact,
			"触发静默 HTTPS Keep-Alive 保活探针",
			"触发静默 HTTPS Keep-Alive 保活探针（经 127.0.0.1:7897）"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if waitSec < 10 || waitSec > 240 {
				if env.Compact {
					return apiclient.ValidateArgsErr("--wait must be between 10 and 240")
				}
				return apiclient.ValidateArgsErr("--wait must be between 10 and 240 seconds")
			}
			if strings.TrimSpace(host) == "" {
				return apiclient.ValidateArgsErr("--host cannot be empty")
			}
			body := map[string]any{
				"wait_seconds": waitSec,
				"target_host":  strings.TrimSpace(host),
			}
			if env.dryRun() {
				body["dry_run"] = true
				return env.WriteObj(body, func() error {
					fmt.Fprintf(env.out(), "[dry-run] POST /api/probe/idle wait=%ds host=%s\n", waitSec, host)
					return nil
				})
			}

			c, err := env.client()
			if err != nil {
				return err
			}
			var started map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/probe/idle", nil, body, &started)
			if err != nil {
				return err
			}
			if !follow {
				return env.WriteJSONOr(raw, func() error {
					if env.Compact {
						fmt.Fprintf(env.out(), "probe started: id=%v status=%s\n", started["id"], apiclient.AsString(started, "status"))
						return nil
					}
					fmt.Fprintf(env.out(), "probe started: id=%v status=%s wait=%ds host=%s\n",
						started["id"], apiclient.AsString(started, "status"), waitSec, host)
					return nil
				})
			}

			probeID := fmt.Sprint(started["id"])
			waitWindow := time.Duration(waitSec+30) * time.Second
			deadline := time.Now().Add(waitWindow)
			if t := env.timeout(); t > waitWindow {
				deadline = time.Now().Add(t)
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
						return env.WriteObj(m, func() error {
							elapsed, _ := apiclient.AsFloat(m, "elapsed_s")
							fmt.Fprintf(env.out(), "probe %s finished: status=%s elapsed=%.1fs chain=%s detail=%s\n",
								probeID, status, elapsed, apiclient.AsString(m, "proxy_chain"), apiclient.AsString(m, "detail"))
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
	cmd.Flags().IntVar(&waitSec, "wait", 75, pickStr(env.Compact,
		"silent wait seconds (10..240)",
		"silent wait seconds (10..240)"))
	cmd.Flags().StringVar(&host, "host", "www.gstatic.com", pickStr(env.Compact,
		"target HTTPS host",
		"target HTTPS host for probe"))
	cmd.Flags().BoolVar(&follow, "follow", false, "wait until the probe finishes and print result")
	return cmd
}
