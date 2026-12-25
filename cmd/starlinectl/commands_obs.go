package main

import (
	"fmt"
	"net/http"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func newHealthCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "health",
		Short: "查询守护进程健康探活（/api/health）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/health", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				uptime, _ := apiclient.AsFloat(res, "uptime_s")
				fmt.Fprintf(opts.out, "ok=%v version=%s mihomo_connected=%v samples=%d uptime=%.0fs\n",
					apiclient.AsBool(res, "ok"),
					apiclient.AsString(res, "version"),
					apiclient.AsBool(res, "mihomo_connected"),
					apiclient.AsInt(res, "sample_count"),
					uptime,
				)
				return nil
			})
		},
	}
}
