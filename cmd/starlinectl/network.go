package main

import (
	"fmt"
	"net/http"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func newNetworkCmd(opts *cliOptions) *cobra.Command {
	root := &cobra.Command{Use: "network", Short: "管理星轨的网络接管"}
	root.AddCommand(&cobra.Command{Use: "recover", Short: "关闭星轨 TUN 并还原系统代理，保留启动设置", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if opts.dryRun {
			return opts.writeObj(map[string]any{"dry_run": true, "action": "network.recover"}, func() error {
				fmt.Fprintln(opts.out, "[dry-run] disable Starline TUN and restore the previous system proxy")
				return nil
			})
		}
		if !opts.yes {
			return apiclient.ExitErr(apiclient.ExitConfirmRefused, "network recover requires --yes")
		}
		c, err := opts.client()
		if err != nil {
			return err
		}
		var result map[string]any
		_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/network/recover", nil, map[string]bool{"confirm": true}, &result)
		if err != nil {
			return err
		}
		if err := opts.writeJSONOr(raw, func() error {
			fmt.Fprintf(opts.out, "system_proxy=%s tun=%s\n", apiclient.AsString(result, "system_proxy"), apiclient.AsString(result, "tun"))
			return nil
		}); err != nil {
			return err
		}
		if !apiclient.AsBool(result, "ok") {
			return apiclient.ExitErr(apiclient.ExitRuntimeErr, "network recovery incomplete; check system_proxy and tun results")
		}
		return nil
	}})
	return root
}
