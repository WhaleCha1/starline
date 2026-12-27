package main

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
	"starline/internal/website"
)

func newWebsiteCmd(opts *cliOptions) *cobra.Command {
	return newTargetCmd(opts, "website", "精确网站分流")
}

func newAssignmentCmd(opts *cliOptions) *cobra.Command {
	return newTargetCmd(opts, "assignment", "AI 服务、网站与应用分流")
}

// Both commands share the revision and dry-run contract. Keep the original
// website endpoint and arguments usable with a website-only daemon.
func newTargetCmd(opts *cliOptions, name, scope string) *cobra.Command {
	base := "/api/" + name + "s"
	cmd := &cobra.Command{
		Use:   name,
		Short: "管理当前配置的" + scope + "，预览、应用并核对新连接",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "查看当前配置、可用策略组、" + scope + "和验证状态",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := opts.client()
				if err != nil {
					return err
				}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, base, nil, nil, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					fmt.Fprintf(opts.out, "profile: %s (%s)\ngroups: %s\n", apiclient.AsString(res, "profile_name"),
						apiclient.AsString(res, "profile_id"), strings.Join(apiclient.AsStringSlice(res, "groups"), ", "))
					if name == "assignment" {
						for _, item := range apiclient.AsSlice(res, "services") {
							svc, _ := item.(map[string]any)
							fmt.Fprintf(opts.out, "service: %s (%s)  hosts=%s\n", apiclient.AsString(svc, "id"),
								apiclient.AsString(svc, "name"), strings.Join(apiclient.AsStringSlice(svc, "hosts"), ", "))
						}
						fmt.Fprintf(opts.out, "observed processes: %s\n", strings.Join(apiclient.AsStringSlice(res, "processes"), ", "))
					}
					for _, item := range apiclient.AsSlice(res, "rules") {
						rule, _ := item.(map[string]any)
						label := apiclient.AsString(rule, "host")
						if name == "assignment" {
							label = apiclient.AsString(rule, "kind") + " " + apiclient.AsString(rule, "target")
						}
						fmt.Fprintf(opts.out, "%s -> %s  status=%s  change_id=%s\n", label,
							apiclient.AsString(rule, "group"), apiclient.AsString(rule, "status"), apiclient.AsString(rule, "change_id"))
						if apiclient.AsString(rule, "kind") == "service" {
							fmt.Fprintf(opts.out, "  pinned hosts: %s\n  matched hosts: %s\n",
								strings.Join(apiclient.AsStringSlice(rule, "hosts"), ", "), strings.Join(apiclient.AsStringSlice(rule, "matched_hosts"), ", "))
						}
					}
					return nil
				})
			},
		},
		newTargetChangeCmd(opts, name, base, "preview", "编译预览分流变更，不保存"),
		newTargetChangeCmd(opts, name, base, "apply", "按预览 revision 应用分流变更，--dry-run 仅编译预览"),
		newTargetChangeCmd(opts, name, base, "undo", "预览撤销最近一次分流变更，提供 --revision 后执行"),
		newTargetChangeCmd(opts, name, base, "remove", "预览移除当前配置的分流规则，提供 --revision 后执行"),
	)
	return cmd
}

var serviceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

func normalizeRouteTarget(kind, target string) (string, error) {
	switch kind {
	case "website":
		host := strings.TrimSuffix(strings.ToLower(target), ".")
		if !website.ValidHost(host) {
			return "", apiclient.ValidateArgsErr("expected a bare DNS hostname such as api.example.com, without credentials, port or URL")
		}
		return host, nil
	case "service":
		id := strings.ToLower(target)
		if !serviceIDPattern.MatchString(id) {
			return "", apiclient.ValidateArgsErr("expected a service ID from assignment list")
		}
		return id, nil
	case "process":
		process := website.NormalizeProcess(target)
		if process == "" {
			return "", apiclient.ValidateArgsErr("expected a Windows executable name such as editor.exe, without a path")
		}
		return process, nil
	default:
		return "", apiclient.ValidateArgsErr("expected target kind service, website or process")
	}
}

func newTargetChangeCmd(opts *cliOptions, name, base, action, description string) *cobra.Command {
	var group, changeID, revision string
	usage, count := "<host>", 1
	if name == "assignment" {
		usage, count = "<service|website|process> <target>", 2
	}
	cmd := &cobra.Command{
		Use:   action + " " + usage,
		Short: description,
		Args:  cobra.ExactArgs(count),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Reject a URL before constructing the HTTP client. Never echo
			// credentials, query parameters or other raw host input in errors.
			kind := "website"
			if name == "assignment" {
				kind = args[0]
			}
			target, err := normalizeRouteTarget(kind, args[len(args)-1])
			if err != nil {
				return err
			}
			body := map[string]any{"group": ""}
			label := target
			if name == "assignment" {
				body["kind"], body["target"] = kind, target
				label = kind + " " + target
			} else {
				body["host"] = target
			}
			switch action {
			case "undo":
				if strings.TrimSpace(changeID) == "" {
					return apiclient.ValidateArgsErr(name + " undo requires --change-id from " + name + " list")
				}
				body["undo_change_id"] = changeID
			case "remove":
				body["remove"] = true
			default:
				if strings.TrimSpace(group) == "" {
					return apiclient.ValidateArgsErr(name + " preview and apply require --group from " + name + " list")
				}
				body["group"] = group
			}

			// Never acquire a fresh revision on the caller's behalf. The user
			// must have reviewed the state bound to that particular revision.
			revision = strings.TrimSpace(revision)
			if action == "apply" && revision == "" && !opts.dryRun {
				return apiclient.ValidateArgsErr(name + " apply requires --revision from " + name + " preview")
			}
			commit := revision != "" && !opts.dryRun
			path := base + "/preview"
			if commit {
				path = base + "/apply"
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
					fmt.Fprintf(opts.out, "saved: %s  reloaded=%t  change_id=%s\n", label, apiclient.AsBool(res, "reloaded"), apiclient.AsString(res, "change_id"))
				} else {
					fmt.Fprintf(opts.out, "preview: %s (%s)  %s  %q -> %q\nrevision: %s\n",
						apiclient.AsString(res, "profile_name"), apiclient.AsString(res, "profile_id"), label,
						apiclient.AsString(res, "previous_group"), apiclient.AsString(res, "group"), apiclient.AsString(res, "revision"))
					if previous := apiclient.AsStringSlice(res, "previous_hosts"); len(previous) > 0 {
						fmt.Fprintf(opts.out, "previous hosts: %s\n", strings.Join(previous, ", "))
					}
					if hosts := apiclient.AsStringSlice(res, "hosts"); len(hosts) > 0 {
						fmt.Fprintf(opts.out, "exact hosts: %s\n", strings.Join(hosts, ", "))
					}
					if kind == "process" {
						fmt.Fprintln(opts.out, "scope: all routed connections identified by this executable name, after exact host rules")
						if apiclient.AsBool(res, "shared_process") {
							fmt.Fprintln(opts.out, "warning: shared executable may route unrelated apps or browser tabs")
						}
					}
				}
				for _, warning := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "warning: %s\n", warning)
				}
				return nil
			})
		},
	}
	if action == "preview" || action == "apply" {
		cmd.Flags().StringVar(&group, "group", "", "existing policy group from "+name+" list")
	}
	if action == "undo" {
		cmd.Flags().StringVar(&changeID, "change-id", "", "latest change ID for this target from "+name+" list")
	}
	if action != "preview" {
		cmd.Flags().StringVar(&revision, "revision", "", "reviewed revision from the matching preview")
	}
	return cmd
}
