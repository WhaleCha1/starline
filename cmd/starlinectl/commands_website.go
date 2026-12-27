package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
	"starline/internal/website"
)

func newWebsiteCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "website",
		Short: "管理当前配置的精确网站分流，预览、应用并核对新连接",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "查看当前配置、可用策略组、网站分流和验证状态",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := opts.client()
				if err != nil {
					return err
				}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/websites", nil, nil, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					fmt.Fprintf(opts.out, "profile: %s (%s)\ngroups: %s\n", apiclient.AsString(res, "profile_name"),
						apiclient.AsString(res, "profile_id"), strings.Join(apiclient.AsStringSlice(res, "groups"), ", "))
					for _, item := range apiclient.AsSlice(res, "rules") {
						rule, _ := item.(map[string]any)
						fmt.Fprintf(opts.out, "%s -> %s  status=%s  change_id=%s\n", apiclient.AsString(rule, "host"),
							apiclient.AsString(rule, "group"), apiclient.AsString(rule, "status"), apiclient.AsString(rule, "change_id"))
					}
					return nil
				})
			},
		},
		newWebsiteChangeCmd(opts, "preview", "编译预览网站分流，不保存"),
		newWebsiteChangeCmd(opts, "apply", "按预览 revision 应用网站分流，--dry-run 仅编译预览"),
		newWebsiteChangeCmd(opts, "undo", "预览撤销最近一次网站分流变更，提供 --revision 后执行"),
		newWebsiteChangeCmd(opts, "remove", "预览移除当前配置的网站规则，提供 --revision 后执行"),
	)
	return cmd
}

func newWebsiteChangeCmd(opts *cliOptions, action, description string) *cobra.Command {
	var group, changeID, revision string
	cmd := &cobra.Command{
		Use:   action + " <host>",
		Short: description,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Reject a URL before constructing the HTTP client. Never echo
			// credentials, query parameters or other raw host input in errors.
			host := strings.TrimSuffix(strings.ToLower(args[0]), ".")
			if !website.ValidHost(host) {
				return apiclient.ValidateArgsErr("expected a bare DNS hostname such as api.example.com, without credentials, port or URL")
			}
			body := map[string]any{"host": host, "group": ""}
			switch action {
			case "undo":
				if strings.TrimSpace(changeID) == "" {
					return apiclient.ValidateArgsErr("website undo requires --change-id from website list")
				}
				body["undo_change_id"] = changeID
			case "remove":
				body["remove"] = true
			default:
				if strings.TrimSpace(group) == "" {
					return apiclient.ValidateArgsErr("website preview and apply require --group from website list")
				}
				body["group"] = group
			}

			// Never acquire a fresh revision on the caller's behalf. The user
			// must have reviewed the state bound to that particular revision.
			revision = strings.TrimSpace(revision)
			if action == "apply" && revision == "" && !opts.dryRun {
				return apiclient.ValidateArgsErr("website apply requires --revision from website preview")
			}
			commit := revision != "" && !opts.dryRun
			path := "/api/websites/preview"
			if commit {
				path = "/api/websites/apply"
				body["revision"] = revision
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, path, nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				if commit {
					fmt.Fprintf(opts.out, "saved: %s  reloaded=%t  change_id=%s\n", host, apiclient.AsBool(res, "reloaded"), apiclient.AsString(res, "change_id"))
				} else {
					fmt.Fprintf(opts.out, "preview: %s (%s)  %s  %q -> %q\nrevision: %s\n",
						apiclient.AsString(res, "profile_name"), apiclient.AsString(res, "profile_id"), host,
						apiclient.AsString(res, "previous_group"), apiclient.AsString(res, "group"), apiclient.AsString(res, "revision"))
				}
				for _, warning := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "warning: %s\n", warning)
				}
				return nil
			})
		},
	}
	if action == "preview" || action == "apply" {
		cmd.Flags().StringVar(&group, "group", "", "existing policy group from website list")
	}
	if action == "undo" {
		cmd.Flags().StringVar(&changeID, "change-id", "", "latest change ID for this host from website list")
	}
	if action != "preview" {
		cmd.Flags().StringVar(&revision, "revision", "", "reviewed revision from the matching preview")
	}
	return cmd
}
