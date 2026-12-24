package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
	"starline/internal/svcproto"
)

/* --------------------------------------------------------------------------
   service status [--json]
   -------------------------------------------------------------------------- */

func newServiceCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "查询特权服务 starline-svc 状态",
	}
	cmd.AddCommand(newServiceStatusCmd(opts))
	return cmd
}

func newServiceStatusCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "查看特权服务可用性与 TUN 状态",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/service/status", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "available=%v connected=%v state=%s tun_enabled=%v mode=%s kernel_version=%s\n",
					apiclient.AsBool(res, "available"),
					apiclient.AsBool(res, "connected"),
					apiclient.AsString(res, "state"),
					apiclient.AsBool(res, "tun_enabled"),
					apiclient.AsString(res, "mode"),
					apiclient.AsString(res, "kernel_version"),
				)
				if hint := apiclient.AsString(res, "install_hint"); hint != "" {
					fmt.Fprintf(opts.out, "hint: %s\n", hint)
				}
				return nil
			})
		},
	}
}

/* --------------------------------------------------------------------------
   tun {status|enable|disable} [--yes] [--json]
   -------------------------------------------------------------------------- */

func newTunCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tun",
		Short: "查询或开关 TUN 增强模式（需特权服务）",
	}
	cmd.AddCommand(
		newTunStatusCmd(opts),
		newTunToggleCmd(opts, "enable", "开启 TUN 增强模式（需 --yes）", true),
		newTunToggleCmd(opts, "disable", "关闭 TUN 增强模式（需 --yes）", false),
	)
	return cmd
}

func newTunStatusCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "查看当前 TUN 开关与服务可用性",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/service/status", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "tun_enabled=%v available=%v state=%s\n",
					apiclient.AsBool(res, "tun_enabled"), apiclient.AsBool(res, "available"), apiclient.AsString(res, "state"))
				if !apiclient.AsBool(res, "available") {
					if hint := apiclient.AsString(res, "install_hint"); hint != "" {
						fmt.Fprintf(opts.out, "hint: %s\n", hint)
					}
				}
				return nil
			})
		},
	}
}

func newTunToggleCmd(opts *cliOptions, use, short string, enabled bool) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "tun." + use, "enabled": enabled}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/tun enabled=%v\n", enabled)
					return nil
				})
			}
			if !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "tun %s requires --yes", use)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/tun", nil, map[string]any{"enabled": enabled}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "tun %s ok (tun_enabled=%v)\n", use, apiclient.AsBool(res, "tun_enabled"))
				return nil
			})
		},
	}
}

/* --------------------------------------------------------------------------
   kernel upgrade <version> --yes [--json]
   -------------------------------------------------------------------------- */

func newKernelUpgradeCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "upgrade <version>",
		Short: "经自签清单升级托管 Mihomo 内核（仅接受安全 semver，需 --yes）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			version := strings.TrimSpace(args[0])
			if err := svcproto.ValidateSemver(version); err != nil {
				return apiclient.ValidateArgsErr("invalid version: must be a safe semver string (no URL or path)")
			}
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "kernel.upgrade", "version": version}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/kernel/upgrade version=%s confirm=true\n", version)
					return nil
				})
			}
			if !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "upgrading kernel to %s requires --yes", version)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/kernel/upgrade", nil, map[string]any{
				"version": version,
				"confirm": true,
			}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "kernel upgrade ok (version=%s ok=%v)\n", apiclient.AsString(res, "version"), apiclient.AsBool(res, "ok"))
				return nil
			})
		},
	}
}
