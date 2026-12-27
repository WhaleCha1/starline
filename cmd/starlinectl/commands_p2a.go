package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
	"starline/internal/yamlguard"
)

/* --------------------------------------------------------------------------
   profile {list|add|get|activate|refresh|delete|migration|import-clash}
   -------------------------------------------------------------------------- */

func newProfileCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "管理订阅 Profile（remote / local / clash_import）",
	}
	cmd.AddCommand(
		newProfileListCmd(opts),
		newProfileGetCmd(opts),
		newProfileAddCmd(opts),
		newProfileActivateCmd(opts),
		newProfileRefreshCmd(opts),
		newProfileDeleteCmd(opts),
		newMigrationCmd(opts),
		newProfileImportClashCmd(opts),
		newProfileCompilePreviewCmd(opts),
	)
	return cmd
}

func newProfileListCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出全部订阅（脱敏，无明文 URL/token/YAML）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/profiles", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				profiles := apiclient.AsSlice(res, "profiles")
				if len(profiles) == 0 {
					fmt.Fprintln(opts.out, "no profiles")
					return nil
				}
				for _, it := range profiles {
					m, ok := it.(map[string]any)
					if !ok {
						continue
					}
					mark := " "
					if apiclient.AsBool(m, "active") {
						mark = "*"
					}
					fmt.Fprintf(opts.out, "%s %-18s %-12s %-20s has_url=%-5v host=%s\n",
						mark,
						apiclient.AsString(m, "id"),
						apiclient.AsString(m, "kind"),
						apiclient.AsString(m, "name"),
						apiclient.AsBool(m, "has_url"),
						apiclient.AsString(m, "url_host"),
					)
				}
				return nil
			})
		},
	}
}

func newProfileGetCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "查看单个订阅详情（脱敏）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/profiles/"+url.PathEscape(args[0]), nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "id=%s name=%s kind=%s active=%v has_url=%v host=%s\n",
					apiclient.AsString(res, "id"), apiclient.AsString(res, "name"), apiclient.AsString(res, "kind"),
					apiclient.AsBool(res, "active"), apiclient.AsBool(res, "has_url"), apiclient.AsString(res, "url_host"))
				if le := apiclient.AsString(res, "last_error"); le != "" {
					fmt.Fprintf(opts.out, "last_error: %s\n", le)
				}
				return nil
			})
		},
	}
}

func readSubscriptionURL(in io.Reader) (string, error) {
	// Never ask an interactive terminal to echo a subscription secret.
	if f, ok := in.(*os.File); ok {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return "", apiclient.ValidateArgsErr("--url-stdin requires piped or redirected input")
		}
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(raw) > limit || !utf8.Valid(raw) {
		return "", apiclient.ValidateArgsErr("expected a UTF-8 subscription URL on stdin (max 64 KiB)")
	}
	return strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff")), nil
}

func newProfileAddCmd(opts *cliOptions) *cobra.Command {
	var name, kind, subURL, filePath, userAgent string
	var intervalMin int
	var fetchNow, urlStdin bool
	cmd := &cobra.Command{
		Use:   "add",
		Short: "新增 remote 或 local 订阅，不切换当前配置",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return apiclient.ValidateArgsErr("profile add accepts flags only; use --url-stdin or --file")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			kind = strings.ToLower(strings.TrimSpace(kind))
			if strings.TrimSpace(name) == "" {
				return apiclient.ValidateArgsErr("--name is required")
			}
			if kind != "remote" && kind != "local" {
				return apiclient.ValidateArgsErr("--kind must be remote or local")
			}
			body := map[string]any{
				"name":       strings.TrimSpace(name),
				"kind":       kind,
				"user_agent": userAgent,
			}
			if cmd.Flags().Changed("interval-min") {
				if intervalMin < 0 {
					return apiclient.ValidateArgsErr("--interval-min must be non-negative")
				}
				body["update_interval_min"] = intervalMin
			}
			if kind == "remote" {
				if cmd.Flags().Changed("file") || urlStdin == cmd.Flags().Changed("url") {
					return apiclient.ValidateArgsErr("--kind remote requires either --url-stdin or --url, without --file")
				}
				source := strings.TrimSpace(subURL)
				if urlStdin {
					var err error
					source, err = readSubscriptionURL(cmd.InOrStdin())
					if err != nil {
						return err
					}
				}
				u, err := url.Parse(source)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.IndexFunc(source, unicode.IsSpace) >= 0 {
					return apiclient.ValidateArgsErr("expected one HTTP(S) subscription URL")
				}
				body["url"] = source
				body["fetch_now"] = fetchNow
			} else {
				if strings.TrimSpace(filePath) == "" || urlStdin || cmd.Flags().Changed("url") {
					return apiclient.ValidateArgsErr("--kind local requires --file without subscription URL flags")
				}
				if strings.HasPrefix(filepath.ToSlash(filePath), "//") {
					return apiclient.ValidateArgsErr("--file requires a local YAML file")
				}
				if info, err := os.Stat(filePath); err != nil || !info.Mode().IsRegular() {
					return apiclient.ValidateArgsErr("--file must be a readable regular YAML file")
				}
				data, err := yamlguard.ReadFileLimited(filePath, yamlguard.DefaultMaxBytes)
				if err != nil || !utf8.Valid(data) || len(bytes.TrimSpace(data)) == 0 {
					return apiclient.ValidateArgsErr("expected a nonempty UTF-8 YAML file (max 10 MiB)")
				}
				body["content_yaml"] = string(data)
			}

			if opts.dryRun {
				// Never print subscription URL or raw YAML in dry-run preview.
				preview := map[string]any{
					"dry_run":  true,
					"action":   "profile.add",
					"name":     name,
					"kind":     kind,
					"has_url":  kind == "remote",
					"has_file": kind == "local",
				}
				return opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/profiles name=%q kind=%s\n", name, kind)
					return nil
				})
			}

			var res map[string]any
			var status int
			c, err := opts.client()
			if err == nil {
				status, _, err = c.DoJSON(cmd.Context(), http.MethodPost, "/api/profiles", nil, body, &res)
			}
			if err != nil {
				// Server errors may contain fragments of the submitted URL or YAML.
				code := apiclient.ExitRuntimeErr
				var ce *apiclient.CLIError
				if errors.As(err, &ce) {
					code = ce.Code
				}
				if status == 0 {
					return apiclient.ExitErr(code, "profile creation failed; check daemon, authentication and profile list before retrying")
				}
				return apiclient.ExitErr(code, "profile creation failed (HTTP %d); check profile list before retrying", status)
			}
			// A failed first fetch still creates an inactive profile. Return an
			// actionable receipt without echoing free-form errors or user agents.
			id := apiclient.AsString(res, "id")
			if id == "" {
				return apiclient.ExitErr(apiclient.ExitRuntimeErr, "missing created profile id; check profile list before retrying")
			}
			hasContent := apiclient.AsBool(res, "has_content")
			hasError := apiclient.AsString(res, "last_error") != ""
			receipt := map[string]any{
				"id": id, "name": body["name"], "kind": kind, "active": apiclient.AsBool(res, "active"),
				"has_url": apiclient.AsBool(res, "has_url"), "has_content": hasContent, "has_error": hasError,
				"update_interval_min": apiclient.AsInt(res, "update_interval_min"),
			}
			return opts.writeObj(receipt, func() error {
				fmt.Fprintf(opts.out, "added profile: id=%s name=%q kind=%s has_content=%v has_error=%v\n",
					id, body["name"], kind, hasContent, hasError)
				return nil
			})
		},
	}
	// pflag includes the rejected value in errors (including --url-stdin=<secret>).
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return apiclient.ValidateArgsErr("invalid profile add flags; see profile add --help and pipe secrets through --url-stdin")
	})
	cmd.Flags().StringVar(&name, "name", "", "profile display name")
	cmd.Flags().StringVar(&kind, "kind", "remote", "profile kind (remote|local)")
	cmd.Flags().BoolVar(&urlStdin, "url-stdin", false, "read a single subscription URL from redirected stdin, then EOF")
	cmd.Flags().StringVar(&subURL, "url", "", "subscription URL (prefer --url-stdin to keep secrets out of command history)")
	cmd.Flags().StringVar(&filePath, "file", "", "local YAML file path for --kind local")
	cmd.Flags().StringVar(&userAgent, "user-agent", "", "optional User-Agent header")
	cmd.Flags().IntVar(&intervalMin, "interval-min", 0, "auto update interval in minutes")
	cmd.Flags().BoolVar(&fetchNow, "fetch", true, "fetch remote subscription immediately")
	return cmd
}

func newProfileActivateCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "activate <id>",
		Short: "编译、预检并原子激活指定订阅",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "profile.activate", "id": id}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/profiles/%s/activate\n", id)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/profiles/"+url.PathEscape(id)+"/activate", nil, map[string]any{}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "activated profile %s (reloaded=%v filtered=%d)\n",
					apiclient.AsString(res, "profile_id"), apiclient.AsBool(res, "reloaded"), apiclient.AsInt(res, "filtered_count"))
				for _, w := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "  warning: %s\n", w)
				}
				return nil
			})
		},
	}
}

func newProfileRefreshCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "refresh <id>",
		Short: "刷新远端订阅",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "profile.refresh", "id": id}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/profiles/%s/refresh\n", id)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/profiles/"+url.PathEscape(id)+"/refresh", nil, map[string]any{}, &res)
			if err != nil {
				return err
			}
			if err := opts.writeJSONOr(raw, func() error {
				reloadErr := apiclient.AsString(res, "reload_error")
				fmt.Fprintf(opts.out, "refreshed profile %s (not_modified=%v reloaded=%v)\n",
					id, apiclient.AsBool(res, "not_modified"), apiclient.AsBool(res, "reloaded"))
				for _, w := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "  warning: %s\n", w)
				}
				if reloadErr != "" {
					fmt.Fprintf(opts.out, "  reload_error: %s\n", reloadErr)
				}
				return nil
			}); err != nil {
				return err
			}
			if reloadErr := apiclient.AsString(res, "reload_error"); reloadErr != "" {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "profile %s reload failed: %s", id, reloadErr)
			}
			return nil
		},
	}
}

func newProfileDeleteCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id>",
		Short: "删除订阅（需 --yes）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "profile.delete", "id": id}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] DELETE /api/profiles/%s\n", id)
					return nil
				})
			}
			if !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "deleting profile %s requires --yes", id)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodDelete, "/api/profiles/"+url.PathEscape(id), nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "deleted profile %s\n", id)
				return nil
			})
		},
	}
}

func newProfileImportClashCmd(opts *cliOptions) *cobra.Command {
	var name string
	var activate bool
	cmd := &cobra.Command{
		Use:   "import-clash <path>",
		Short: "从用户显式指定的 Clash 配置路径/目录导入（绝不后台盲扫）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := strings.TrimSpace(args[0])
			if p == "" {
				return apiclient.ValidateArgsErr("explicit path argument is required")
			}
			body := map[string]any{"path": p, "activate": activate}
			if strings.TrimSpace(name) != "" {
				body["name"] = strings.TrimSpace(name)
			}
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "profile.import-clash", "path": p, "activate": activate}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/profiles/import-clash path=%q\n", p)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/profiles/import-clash", nil, body, &res)
			if err != nil {
				return err
			}
			if err := opts.writeJSONOr(raw, func() error {
				prof := apiclient.AsMap(res, "profile")
				fmt.Fprintf(opts.out, "imported profile: id=%s name=%s activated=%v unsupported_scripts=%v\n",
					apiclient.AsString(prof, "id"), apiclient.AsString(prof, "name"), apiclient.AsBool(res, "activated"), apiclient.AsBool(res, "has_unsupported_scripts"))
				for _, w := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "  warning: %s\n", w)
				}
				if reloadErr := apiclient.AsString(res, "reload_error"); reloadErr != "" {
					fmt.Fprintf(opts.out, "  reload_error: %s\n", reloadErr)
				}
				return nil
			}); err != nil {
				return err
			}
			if reloadErr := apiclient.AsString(res, "reload_error"); reloadErr != "" {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "profile imported, but activation failed: %s", reloadErr)
			}
			if activate && !apiclient.AsBool(res, "activated") {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "profile imported, but was not activated")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "optional profile display name")
	cmd.Flags().BoolVar(&activate, "activate", false, "activate immediately after import")
	return cmd
}

func newProfileCompilePreviewCmd(opts *cliOptions) *cobra.Command {
	var preset, patchJSON, customYAMLFile string
	cmd := &cobra.Command{
		Use:   "compile-preview <id>",
		Short: "无副作用预览订阅编译结果（规则数/分组数/不变量/脱敏规则预览）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if id == "" {
				return apiclient.ValidateArgsErr("profile id is required")
			}
			body := map[string]any{}
			hasPatch := cmd.Flags().Changed("patch")
			hasCustomYAML := cmd.Flags().Changed("custom-yaml")
			if cmd.Flags().Changed("preset") {
				p := strings.ToLower(strings.TrimSpace(preset))
				if p != "balanced" && p != "long_conn" {
					return apiclient.ValidateArgsErr("--preset must be balanced or long_conn")
				}
				body["preset"] = p
			}
			if hasPatch {
				var parsed map[string]any
				if err := json.Unmarshal([]byte(patchJSON), &parsed); err != nil {
					return apiclient.WrapExitErr(apiclient.ExitBadArgs, "invalid --patch JSON", err)
				}
				compact, err := json.Marshal(parsed)
				if err != nil {
					return apiclient.WrapExitErr(apiclient.ExitBadArgs, "encode --patch JSON", err)
				}
				body["patch_json"] = string(compact)
			}
			if hasCustomYAML {
				data, err := os.ReadFile(customYAMLFile)
				if err != nil {
					return apiclient.WrapExitErr(apiclient.ExitBadArgs, "read --custom-yaml file", err)
				}
				body["custom_yaml"] = string(data)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/profiles/"+url.PathEscape(id)+"/compile-preview", nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "profile=%s rules=%d groups=%d filtered=%d dns=%v sniffer=%v\n",
					id,
					apiclient.AsInt(res, "rule_count"),
					apiclient.AsInt(res, "proxy_group_count"),
					apiclient.AsInt(res, "filtered_count"),
					apiclient.AsBool(res, "dns_enabled"),
					apiclient.AsBool(res, "sniffer_enabled"),
				)
				for _, w := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "  warning: %s\n", w)
				}
				for _, rl := range apiclient.AsStringSlice(res, "rules_preview") {
					fmt.Fprintf(opts.out, "  %s\n", rl)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&preset, "preset", "", "override preset to preview (balanced|long_conn)")
	cmd.Flags().StringVar(&patchJSON, "patch", "", "typed patch JSON object to preview")
	cmd.Flags().StringVar(&customYAMLFile, "custom-yaml", "", "path to custom YAML merge file to preview")
	return cmd
}

/* --------------------------------------------------------------------------
   override {get|set}
   -------------------------------------------------------------------------- */

func newOverrideCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "override",
		Short: "管理订阅的声明式覆写（预设/过滤芯片/patch/custom_yaml）",
	}
	cmd.AddCommand(newOverrideGetCmd(opts), newOverrideSetCmd(opts))
	return cmd
}

func newOverrideGetCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "get <profile_id>",
		Short: "读取订阅覆写配置",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/profiles/"+url.PathEscape(args[0])+"/overrides", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				etag := apiclient.AsString(res, "etag")
				if etag != "" {
					fmt.Fprintf(opts.out, "profile_id=%s preset=%s updated_at=%s etag=%s\n",
						apiclient.AsString(res, "profile_id"), apiclient.AsString(res, "preset"), apiclient.AsString(res, "updated_at"), etag)
					return nil
				}
				fmt.Fprintf(opts.out, "profile_id=%s preset=%s updated_at=%s\n",
					apiclient.AsString(res, "profile_id"), apiclient.AsString(res, "preset"), apiclient.AsString(res, "updated_at"))
				return nil
			})
		},
	}
}

func newOverrideSetCmd(opts *cliOptions) *cobra.Command {
	var preset, patchJSON, customYAMLFile, ifMatch string
	var apply bool
	cmd := &cobra.Command{
		Use:   "set <profile_id>",
		Short: "更新订阅覆写配置",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			body := map[string]any{"apply": apply}
			hasPatch := cmd.Flags().Changed("patch")
			hasCustomYAML := cmd.Flags().Changed("custom-yaml")
			if cmd.Flags().Changed("preset") {
				p := strings.ToLower(strings.TrimSpace(preset))
				if p != "balanced" && p != "long_conn" {
					return apiclient.ValidateArgsErr("--preset must be balanced or long_conn")
				}
				body["preset"] = p
			}
			if hasPatch {
				var parsed map[string]any
				if err := json.Unmarshal([]byte(patchJSON), &parsed); err != nil {
					return apiclient.WrapExitErr(apiclient.ExitBadArgs, "invalid --patch JSON", err)
				}
				body["patch"] = parsed
			}
			if hasCustomYAML {
				data, err := os.ReadFile(customYAMLFile)
				if err != nil {
					return apiclient.WrapExitErr(apiclient.ExitBadArgs, "read --custom-yaml file", err)
				}
				body["custom_yaml"] = string(data)
			}
			ifMatchVal := strings.TrimSpace(ifMatch)
			if opts.dryRun {
				preview := map[string]any{
					"dry_run":         true,
					"action":          "override.set",
					"profile_id":      id,
					"preset":          preset,
					"has_patch":       hasPatch,
					"has_custom_yaml": hasCustomYAML,
					"apply":           apply,
				}
				if ifMatchVal != "" {
					preview["if_match"] = ifMatchVal
				}
				return opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] PUT /api/profiles/%s/overrides (apply=%v, has_patch=%v, has_custom_yaml=%v)\n", id, apply, hasPatch, hasCustomYAML)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var hdr http.Header
			if ifMatchVal != "" {
				hdr = http.Header{"If-Match": []string{ifMatchVal}}
			}
			var res map[string]any
			_, raw, respHdr, err := c.DoJSONWithHeaders(cmd.Context(), http.MethodPut, "/api/profiles/"+url.PathEscape(id)+"/overrides", nil, hdr, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				etag := respHdr.Get("ETag")
				if etag != "" {
					fmt.Fprintf(opts.out, "updated overrides for %s (applied=%v etag=%s)\n", id, apiclient.AsBool(res, "applied"), etag)
					return nil
				}
				fmt.Fprintf(opts.out, "updated overrides for %s (applied=%v)\n", id, apiclient.AsBool(res, "applied"))
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&preset, "preset", "", "override preset (balanced|long_conn)")
	cmd.Flags().StringVar(&patchJSON, "patch", "", "typed patch JSON object")
	cmd.Flags().StringVar(&customYAMLFile, "custom-yaml", "", "path to custom YAML merge file")
	cmd.Flags().StringVar(&ifMatch, "if-match", "", "optional ETag value for optimistic concurrency (If-Match header)")
	cmd.Flags().BoolVar(&apply, "apply", true, "recompile and reload if active")
	return cmd
}

/* --------------------------------------------------------------------------
   kernel {status|start|stop|restart|reload|switch-port}
   -------------------------------------------------------------------------- */

func newKernelCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "kernel",
		Short: "控制托管 Mihomo 内核生命周期与端口",
	}
	cmd.AddCommand(
		newKernelStatusCmd(opts),
		newKernelActionCmd(opts, "start", "启动托管内核", "/api/kernel/start"),
		newKernelActionCmd(opts, "stop", "停止托管内核", "/api/kernel/stop"),
		newKernelActionCmd(opts, "restart", "重启托管内核", "/api/kernel/restart"),
		newKernelActionCmd(opts, "reload", "重载当前激活配置", "/api/kernel/reload"),
		newKernelSwitchPortCmd(opts),
	)
	return cmd
}

func newKernelStatusCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "查看内核状态与能力",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/kernel/status", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "state=%s mode=%s connected=%v version=%s mixed_port=%d restarts=%d\n",
					apiclient.AsString(res, "state"), apiclient.AsString(res, "mode"), apiclient.AsBool(res, "connected"),
					apiclient.AsString(res, "version"), apiclient.AsInt(res, "mixed_port"), apiclient.AsInt(res, "restart_count"))
				if le := apiclient.AsString(res, "last_error"); le != "" {
					fmt.Fprintf(opts.out, "last_error: %s\n", le)
				}
				return nil
			})
		},
	}
}

func newKernelActionCmd(opts *cliOptions, use, short, endpoint string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "kernel." + use}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST %s\n", endpoint)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, endpoint, nil, map[string]any{}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "kernel %s ok (state=%s)\n", use, apiclient.AsString(res, "state"))
				return nil
			})
		},
	}
}

func newKernelSwitchPortCmd(opts *cliOptions) *cobra.Command {
	var port int
	cmd := &cobra.Command{
		Use:   "switch-port",
		Short: "显式切换 mixed-port（需 --yes 确认）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if port < 1 || port > 65535 {
				return apiclient.ValidateArgsErr("--port must be between 1 and 65535")
			}
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "kernel.switch-port", "port": port}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/kernel/switch-port port=%d\n", port)
					return nil
				})
			}
			if !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "switching mixed-port to %d requires --yes", port)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/kernel/switch-port", nil, map[string]any{
				"port":    port,
				"confirm": true,
			}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "mixed-port switched to %d (%s, sysproxy_updated=%v)\n",
					apiclient.AsInt(res, "port"), apiclient.AsString(res, "mixed_proxy_url"), apiclient.AsBool(res, "sysproxy_updated"))
				return nil
			})
		},
	}
	cmd.Flags().IntVar(&port, "port", 0, "target mixed-port (1..65535)")
	return cmd
}

/* --------------------------------------------------------------------------
   sysproxy {status|enable|disable|recover}
   -------------------------------------------------------------------------- */

func newSysproxyCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sysproxy",
		Short: "管理系统代理与崩溃残留恢复",
	}
	cmd.AddCommand(
		newSysproxyStatusCmd(opts),
		newSysproxyActionCmd(opts, "enable", "开启系统代理"),
		newSysproxyActionCmd(opts, "disable", "关闭系统代理并还原快照"),
		newSysproxyActionCmd(opts, "recover", "恢复异常退出残留的系统代理"),
	)
	return cmd
}

func newSysproxyStatusCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "查看当前系统代理状态",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/sysproxy", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "supported=%v enabled=%v server=%s dirty=%v\n",
					apiclient.AsBool(res, "supported"), apiclient.AsBool(res, "enabled"), apiclient.AsString(res, "server"), apiclient.AsBool(res, "dirty"))
				return nil
			})
		},
	}
}

func newSysproxyActionCmd(opts *cliOptions, action, short string) *cobra.Command {
	var bypass, server string
	cmd := &cobra.Command{
		Use:   action,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{"action": action}
			if bypass != "" {
				body["bypass"] = bypass
			}
			if server != "" {
				body["server"] = server
			}
			if opts.dryRun {
				body["dry_run"] = true
				return opts.writeObj(body, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/sysproxy action=%s\n", action)
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/sysproxy", nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "sysproxy %s ok (enabled=%v dirty=%v)\n",
					action, apiclient.AsBool(res, "enabled"), apiclient.AsBool(res, "dirty"))
				return nil
			})
		},
	}
	if action == "enable" {
		cmd.Flags().StringVar(&bypass, "bypass", "", "optional bypass list")
		cmd.Flags().StringVar(&server, "server", "", "optional loopback proxy server host:port")
	}
	return cmd
}

/* --------------------------------------------------------------------------
   rollback / export-diag / assets
   -------------------------------------------------------------------------- */

func newRollbackCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "rollback",
		Short: "回滚到 last_good.yaml 并重载内核",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "rollback"}, func() error {
					fmt.Fprintln(opts.out, "[dry-run] POST /api/rollback")
					return nil
				})
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/rollback", nil, map[string]any{}, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "rollback ok (active=%s)\n", apiclient.AsString(res, "active_config_path"))
				return nil
			})
		},
	}
}

func newExportDiagCmd(opts *cliOptions) *cobra.Command {
	var outPath string
	cmd := &cobra.Command{
		Use:   "export-diag",
		Short: "导出白名单脱敏诊断包（.zip）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			target := strings.TrimSpace(outPath)
			if target == "" {
				target = fmt.Sprintf("starline-diag-%s.zip", time.Now().UTC().Format("20060102-150405"))
			}
			if opts.dryRun {
				return opts.writeObj(map[string]any{"dry_run": true, "action": "export-diag", "output": target}, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/diag/export -> %s\n", target)
					return nil
				})
			}
			if fi, err := os.Lstat(target); err == nil {
				if fi.Mode()&os.ModeSymlink != 0 {
					return apiclient.ExitErr(apiclient.ExitBadArgs, "output path %s must not be a symlink", target)
				}
				if !opts.yes {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "output file %s already exists; re-run with --yes to overwrite", target)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "stat output file", err)
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			dir := filepath.Dir(target)
			if dir == "" {
				dir = "."
			}
			if dir != "." {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "create output directory", err)
				}
			}
			f, err := os.CreateTemp(dir, ".starline-diag-*.tmp")
			if err != nil {
				return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "create temp zip file", err)
			}
			tmpPath := f.Name()
			n, _, dlErr := c.DownloadZIP(cmd.Context(), http.MethodPost, "/api/diag/export", map[string]any{}, f)
			closeErr := f.Close()
			if dlErr != nil {
				_ = os.Remove(tmpPath)
				return dlErr
			}
			if closeErr != nil {
				_ = os.Remove(tmpPath)
				return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "close diagnostic zip file", closeErr)
			}
			if fi, err := os.Lstat(target); err == nil {
				if fi.Mode()&os.ModeSymlink != 0 {
					_ = os.Remove(tmpPath)
					return apiclient.ExitErr(apiclient.ExitBadArgs, "output path %s must not be a symlink", target)
				}
				if !opts.yes {
					_ = os.Remove(tmpPath)
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "output file %s already exists; re-run with --yes to overwrite", target)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				_ = os.Remove(tmpPath)
				return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "stat output file", err)
			}
			if err := os.Rename(tmpPath, target); err != nil {
				_ = os.Remove(tmpPath)
				return apiclient.WrapExitErr(apiclient.ExitRuntimeErr, "finalize diagnostic zip file", err)
			}
			return opts.writeObj(map[string]any{"ok": true, "output": target, "bytes": n}, func() error {
				fmt.Fprintf(opts.out, "exported diagnostic bundle: %s (%d bytes)\n", target, n)
				return nil
			})
		},
	}
	cmd.Flags().StringVarP(&outPath, "output", "o", "", "output .zip file path")
	return cmd
}

func newAssetsCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "assets",
		Short: "查看或同步 Geo 规则资产",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "status",
			Short: "查看 Geo 资产状态",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := opts.client()
				if err != nil {
					return err
				}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/assets/status", nil, nil, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					for _, it := range apiclient.AsSlice(res, "assets") {
						if m, ok := it.(map[string]any); ok {
							fmt.Fprintf(opts.out, "%-22s exists=%-5v size=%d\n",
								apiclient.AsString(m, "name"), apiclient.AsBool(m, "exists"), apiclient.AsInt(m, "size_bytes"))
						}
					}
					return nil
				})
			},
		},
		&cobra.Command{
			Use:   "sync",
			Short: "同步 Geo 规则资产",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				if opts.dryRun {
					return opts.writeObj(map[string]any{"dry_run": true, "action": "assets.sync"}, func() error {
						fmt.Fprintln(opts.out, "[dry-run] POST /api/assets/sync")
						return nil
					})
				}
				c, err := opts.client()
				if err != nil {
					return err
				}
				var res map[string]any
				_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/assets/sync", nil, map[string]any{}, &res)
				if err != nil {
					return err
				}
				return opts.writeJSONOr(raw, func() error {
					fmt.Fprintf(opts.out, "assets synced: ok=%v\n", apiclient.AsBool(res, "ok"))
					return nil
				})
			},
		},
	)
	return cmd
}

func newCoexistenceCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "coexistence",
		Short: "检测宿主机共存冲突（外部代理内核 / Wintun / 系统代理 / PAC）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/coexistence/status", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "conflict=%v port_in_use=%v default_port=%d suggested_port=%d external_sysproxy=%v wintun=%v mode=%s\n",
					apiclient.AsBool(res, "conflict_detected"),
					apiclient.AsBool(res, "port_in_use"),
					apiclient.AsInt(res, "default_port"),
					apiclient.AsInt(res, "suggested_parallel_port"),
					apiclient.AsBool(res, "external_sysproxy"),
					apiclient.AsBool(res, "has_wintun_adapter"),
					apiclient.AsString(res, "recommended_mode"),
				)
				if kernels := apiclient.AsStringSlice(res, "external_kernels"); len(kernels) > 0 {
					fmt.Fprintf(opts.out, "external_kernels: %s\n", strings.Join(kernels, ", "))
				}
				if pac := apiclient.AsString(res, "external_auto_config_url"); pac != "" {
					fmt.Fprintf(opts.out, "external_auto_config_url: %s\n", pac)
				}
				if summary := apiclient.AsString(res, "summary"); summary != "" {
					fmt.Fprintf(opts.out, "summary: %s\n", summary)
				}
				return nil
			})
		},
	}
}
