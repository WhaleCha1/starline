package main

import (
	"fmt"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

type scenarioGroup struct {
	Scenario string `json:"scenario"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Ready    bool   `json:"scenario_ready"`
}

func newScenariosCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "scenarios [ai|video|daily]",
		Short: "按用途查看现有策略组和当前链路状态，不测速或切换",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var filter string
			if len(args) > 0 {
				filter = args[0]
				if filter != "ai" && filter != "video" && filter != "daily" {
					return apiclient.ValidateArgsErr("expected ai, video or daily")
				}
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res struct{ Groups []scenarioGroup }
			_, _, err = c.DoJSON(cmd.Context(), http.MethodGet, "/api/proxies", url.Values{"compact": {"1"}}, nil, &res)
			if err != nil {
				return err
			}
			groups := []scenarioGroup{}
			for _, g := range res.Groups {
				if g.Scenario != "" && (filter == "" || filter == g.Scenario) {
					groups = append(groups, g)
				}
			}
			return opts.writeObj(map[string]any{"groups": groups}, func() error {
				if len(groups) == 0 {
					fmt.Fprintln(opts.out, "No matching scenario groups in the current snapshot.")
				}
				for _, g := range groups {
					fmt.Fprintf(opts.out, "%s  %q  %s  proxy_path_ready=%v\n", g.Scenario, g.Name, g.Type, g.Ready)
				}
				return nil
			})
		},
	}
}
