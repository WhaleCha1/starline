package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
)

func newDoctorCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use: "doctor", Short: "只读检查初始化进度、内核、系统代理归属和订阅维护事项", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var d struct {
				RecentServiceChanges []string `json:"recent_service_changes"`
				Profiles             []struct {
					ID, Kind string
					Active   bool
					Issues   []string
				}
				KernelMode  string       `json:"kernel_mode"`
				KernelState string       `json:"kernel_state"`
				KernelSetup *kernelSetup `json:"kernel_setup"`
				Connected   bool
				SystemProxy string `json:"system_proxy"`
				NextStep    string `json:"next_step"`
			}
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/doctor", nil, nil, &d)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "kernel: %s/%s connected=%v system_proxy=%s\n", d.KernelMode, d.KernelState, d.Connected, d.SystemProxy)
				if setup := d.KernelSetup; setup != nil {
					fmt.Fprintf(opts.out, "kernel setup: %s can_install=%t\n", setup.State, setup.CanInstall)
				}
				for _, p := range d.Profiles {
					fmt.Fprintf(opts.out, "%s %s active=%v issues=[%s]\n", p.ID, p.Kind, p.Active, strings.Join(p.Issues, ", "))
				}
				for _, id := range d.RecentServiceChanges {
					fmt.Fprintf(opts.out, "recent group change: diagnose service %s\n", id)
				}
				fmt.Fprintf(opts.out, "next: %s\n", d.NextStep)
				return nil
			})
		},
	}
}
