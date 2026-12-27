package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

func newDiagnoseCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{Use: "diagnose", Short: "只读诊断网络连接"}
	cmd.AddCommand(&cobra.Command{
		Use:     "service <id>",
		Short:   "检查 AI 服务的实际线路、分流命中和过去 24 小时的断连记录",
		Example: "  starlinectl diagnose service claude --json --compact",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := normalizeRouteTarget("service", args[0])
			if err != nil {
				return err
			}
			if opts.window != "24h" {
				return apiclient.ValidateArgsErr("diagnose service supports only --window 24h")
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res struct {
				Service, Status, Group string
				Hosts                  []string
				MatchedHosts           []string `json:"matched_hosts"`
				LiveAvailable          bool     `json:"live_available"`
				Routes                 []struct {
					Host  string
					Chain []string
					Count int
				}
				History  *struct{ Total, Anomaly, Idle int64 }
				NextStep string `json:"next_step"`
			}
			query := url.Values{"service": {id}}
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/diagnostics/service", query, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "service: %s  status=%s  group=%q\n", res.Service, res.Status, res.Group)
				fmt.Fprintf(opts.out, "exact hosts: %s\nmatched hosts: %s\n", strings.Join(res.Hosts, ", "), strings.Join(res.MatchedHosts, ", "))
				if !res.LiveAvailable {
					fmt.Fprintln(opts.out, "live routes: unavailable")
				} else if len(res.Routes) == 0 {
					fmt.Fprintln(opts.out, "live routes: none observed")
				}
				for _, route := range res.Routes {
					fmt.Fprintf(opts.out, "%s (%d) -> %q\n", route.Host, route.Count, strings.Join(route.Chain, " -> "))
				}
				if h := res.History; h != nil {
					fmt.Fprintf(opts.out, "24h (all profiles): closed=%d anomaly=%d idle=%d\n", h.Total, h.Anomaly, h.Idle)
				} else {
					fmt.Fprintln(opts.out, "24h (all profiles): unavailable")
				}
				fmt.Fprintf(opts.out, "next: %s\n", res.NextStep)
				return nil
			})
		},
	})
	return cmd
}
