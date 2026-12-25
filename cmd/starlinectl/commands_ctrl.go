package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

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
