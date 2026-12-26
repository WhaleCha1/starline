package main

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

/* --------------------------------------------------------------------------
   rules {stack|global|template}
   -------------------------------------------------------------------------- */

func newRulesCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rules",
		Short: "管理三层规则栈（global / profile override / rule template）",
	}
	cmd.AddCommand(
		newRulesStackCmd(opts),
		newRulesGlobalCmd(opts),
		newRulesTemplateCmd(opts),
	)
	return cmd
}

func newRulesStackCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "stack",
		Short: "查看当前三层规则栈状态、Profile 形态与托管模块",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/rules/stack", nil, nil, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				pid := apiclient.AsString(res, "active_profile_id")
				pname := apiclient.AsString(res, "active_profile_name")
				if pid == "" {
					fmt.Fprintln(opts.out, "active_profile: (none)")
				} else {
					fmt.Fprintf(opts.out, "active_profile: %s (%s)\n", pname, pid)
				}
				tpl := apiclient.AsString(res, "rule_template")
				tcfg := apiclient.AsMap(res, "template_config")
				mirror := ""
				if tcfg != nil {
					mirror = apiclient.AsString(tcfg, "ruleset_mirror")
				}
				if mirror != "" {
					fmt.Fprintf(opts.out, "rule_template:  %s (mirror=%s)\n", tpl, mirror)
				} else {
					fmt.Fprintf(opts.out, "rule_template:  %s\n", tpl)
				}
				if shape := apiclient.AsMap(res, "profile_shape"); shape != nil {
					regions := apiclient.AsStringSlice(shape, "regions")
					regionStr := strings.Join(regions, ",")
					if regionStr == "" {
						regionStr = "-"
					}
					fmt.Fprintf(opts.out, "profile_shape:  kind=%s proxies=%d/%d groups=%d rules=%d rule_providers=%d regions=%s suggest_managed=%v\n",
						apiclient.AsString(shape, "kind"),
						apiclient.AsInt(shape, "usable_proxy_count"),
						apiclient.AsInt(shape, "proxy_count"),
						apiclient.AsInt(shape, "group_count"),
						apiclient.AsInt(shape, "rule_count"),
						apiclient.AsInt(shape, "rule_provider_count"),
						regionStr,
						apiclient.AsBool(shape, "suggest_managed_rules"),
					)
				}
				globalRules := apiclient.AsStringSlice(res, "global_rules")
				prependRules := apiclient.AsStringSlice(res, "profile_prepend_rules")
				fmt.Fprintf(opts.out, "global_rules:   %d (profile_prepend=%d)\n", len(globalRules), len(prependRules))
				modules := apiclient.AsSlice(res, "managed_modules")
				if len(modules) > 0 {
					fmt.Fprintln(opts.out, "managed_modules:")
					for _, it := range modules {
						m, ok := it.(map[string]any)
						if !ok {
							continue
						}
						state := "off"
						if apiclient.AsBool(m, "enabled") {
							state = "on"
						}
						providers := apiclient.AsStringSlice(m, "providers")
						fmt.Fprintf(opts.out, "  %-14s %-3s target=%-12s providers=%d patches=%d\n",
							apiclient.AsString(m, "id"),
							state,
							apiclient.AsString(m, "target_group"),
							len(providers),
							apiclient.AsInt(m, "builtin_patch_count"),
						)
					}
				}
				return nil
			})
		},
	}
}

/* --------------------------------------------------------------------------
   rules global {list|add|set|remove}
   -------------------------------------------------------------------------- */

func newRulesGlobalCmd(opts *cliOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "global",
		Short: "管理跨订阅全局置顶规则（以及快捷规则添加）",
	}
	cmd.AddCommand(
		newRulesGlobalListCmd(opts),
		newRulesGlobalAddCmd(opts),
		newRulesGlobalSetCmd(opts),
		newRulesGlobalRemoveCmd(opts),
		newRulesGlobalRepairCmd(opts),
	)
	return cmd
}

func newRulesGlobalListCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出当前全局置顶规则（global_rules）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, _, err = c.DoJSON(cmd.Context(), http.MethodGet, "/api/rules/stack", nil, nil, &res)
			if err != nil {
				return err
			}
			rules := apiclient.AsStringSlice(res, "global_rules")
			if rules == nil {
				rules = []string{}
			}
			payload := map[string]any{
				"global_rules": rules,
				"count":        len(rules),
			}
			return opts.writeObj(payload, func() error {
				if len(rules) == 0 {
					fmt.Fprintln(opts.out, "no global rules")
					return nil
				}
				for i, rule := range rules {
					fmt.Fprintf(opts.out, "%d  %s\n", i+1, rule)
				}
				return nil
			})
		},
	}
}

func newRulesGlobalAddCmd(opts *cliOptions) *cobra.Command {
	var action, matchType, scope string
	cmd := &cobra.Command{
		Use:   "add <domain>",
		Short: "添加一条置顶快捷规则（默认 scope=global）",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apiclient.ValidateArgsErr("expected single <domain> argument")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			domain := strings.TrimSpace(args[0])
			action = strings.TrimSpace(action)
			if action == "" {
				return apiclient.ValidateArgsErr("--action is required (DIRECT, REJECT, or proxy group name)")
			}
			normMatch := strings.ToLower(strings.TrimSpace(matchType))
			switch normMatch {
			case "", "domain_suffix", "domain-suffix":
				normMatch = "domain_suffix"
			case "domain":
				normMatch = "domain"
			default:
				return apiclient.ValidateArgsErr(fmt.Sprintf("invalid --match %q (allowed: domain_suffix, domain)", matchType))
			}
			normScope := strings.ToLower(strings.TrimSpace(scope))
			switch normScope {
			case "", "global":
				normScope = "global"
			case "profile":
				normScope = "profile"
			default:
				return apiclient.ValidateArgsErr(fmt.Sprintf("invalid --scope %q (allowed: global, profile)", scope))
			}

			body := map[string]any{
				"domain":     domain,
				"match_type": normMatch,
				"action":     action,
				"scope":      normScope,
			}
			if opts.dryRun {
				body["dry_run"] = true
				return opts.writeObj(body, func() error {
					fmt.Fprintf(opts.out, "[dry-run] POST /api/profiles/active/quick-rule domain=%s match=%s action=%s scope=%s\n",
						domain, normMatch, action, normScope)
					return nil
				})
			}

			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/profiles/active/quick-rule", nil, body, &res)
			if err != nil {
				return err
			}
			if err := opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "added rule (scope=%s reloaded=%v): %s\n",
					apiclient.AsString(res, "scope"),
					apiclient.AsBool(res, "reloaded"),
					apiclient.AsString(res, "rule"),
				)
				if re := apiclient.AsString(res, "reload_error"); re != "" {
					fmt.Fprintf(opts.out, "reload_error: %s\n", re)
				}
				return nil
			}); err != nil {
				return err
			}
			if re := apiclient.AsString(res, "reload_error"); re != "" {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "quick rule reload failed: %s", re)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&action, "action", "", "target action: DIRECT, REJECT, or proxy group name")
	cmd.Flags().StringVar(&matchType, "match", "domain_suffix", "match type (domain_suffix|domain)")
	cmd.Flags().StringVar(&scope, "scope", "global", "rule scope (global|profile)")
	return cmd
}

func readRuleLinesFile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, apiclient.WrapExitErr(apiclient.ExitBadArgs, "read --file", err)
	}
	rawLines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		lines = append(lines, s)
	}
	return lines, nil
}

func newRulesGlobalSetCmd(opts *cliOptions) *cobra.Command {
	var rulesFlag []string
	var ruleFlag []string
	var filePath string
	var noApply bool
	cmd := &cobra.Command{
		Use:   "set",
		Short: "全量替换全局置顶规则列表（PUT /api/rules/global）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			hasRules := cmd.Flags().Changed("rules")
			hasRule := cmd.Flags().Changed("rule")
			hasFile := cmd.Flags().Changed("file")
			if !hasRules && !hasRule && !hasFile {
				return apiclient.ValidateArgsErr("at least one of --rules, --rule, or --file is required")
			}

			rules := make([]string, 0, len(rulesFlag)+len(ruleFlag))
			if hasFile {
				fileRules, err := readRuleLinesFile(filePath)
				if err != nil {
					return err
				}
				rules = append(rules, fileRules...)
			}
			for _, r := range rulesFlag {
				rules = append(rules, strings.TrimSpace(r))
			}
			for _, r := range ruleFlag {
				rules = append(rules, strings.TrimSpace(r))
			}

			apply := !noApply
			body := map[string]any{
				"rules": rules,
				"apply": apply,
			}
			if opts.dryRun {
				preview := map[string]any{
					"dry_run": true,
					"action":  "rules.global.set",
					"rules":   rules,
					"count":   len(rules),
					"apply":   apply,
				}
				return opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] PUT /api/rules/global count=%d apply=%v\n", len(rules), apply)
					return nil
				})
			}

			c, err := opts.client()
			if err != nil {
				return err
			}
			if !opts.yes {
				var stack map[string]any
				if _, _, err := c.DoJSON(cmd.Context(), http.MethodGet, "/api/rules/stack", nil, nil, &stack); err != nil {
					return err
				}
				existing := apiclient.AsStringSlice(stack, "global_rules")
				if len(rules) == 0 && len(existing) > 0 {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "clearing all %d global rule(s) requires --yes", len(existing))
				}
				if len(rules) < len(existing) {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "replacing %d global rule(s) with %d rule(s) shrinks the list; re-run with --yes", len(existing), len(rules))
				}
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPut, "/api/rules/global", nil, body, &res)
			if err != nil {
				return err
			}
			if err := opts.writeJSONOr(raw, func() error {
				saved := apiclient.AsStringSlice(res, "rules")
				fmt.Fprintf(opts.out, "updated global rules: count=%d reloaded=%v\n",
					len(saved), apiclient.AsBool(res, "reloaded"))
				if re := apiclient.AsString(res, "reload_error"); re != "" {
					fmt.Fprintf(opts.out, "reload_error: %s\n", re)
				}
				for _, w := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "  warning: %s\n", w)
				}
				return nil
			}); err != nil {
				return err
			}
			if re := apiclient.AsString(res, "reload_error"); re != "" {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "global rules reload failed: %s", re)
			}
			return nil
		},
	}
	// StringArrayVar preserves commas inside Mihomo rules (e.g. DOMAIN-SUFFIX,example.com,DIRECT).
	cmd.Flags().StringArrayVar(&rulesFlag, "rules", nil, "global rule line (repeatable; preserves commas)")
	cmd.Flags().StringArrayVar(&ruleFlag, "rule", nil, "alias for --rules (repeatable; preserves commas)")
	cmd.Flags().StringVar(&filePath, "file", "", "path to newline-separated rule file (blank and # lines ignored)")
	cmd.Flags().BoolVar(&noApply, "no-apply", false, "persist without reloading active kernel")
	return cmd
}

func newRulesGlobalRemoveCmd(opts *cliOptions) *cobra.Command {
	var noApply bool
	cmd := &cobra.Command{
		Use:   "remove <index-or-exact-rule>",
		Short: "按 1-based 序号或精确规则文本移除一条全局置顶规则",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
				return apiclient.ValidateArgsErr("expected single <index-or-exact-rule> argument")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target := strings.TrimSpace(args[0])
			c, err := opts.client()
			if err != nil {
				return err
			}
			var stack map[string]any
			_, _, err = c.DoJSON(cmd.Context(), http.MethodGet, "/api/rules/stack", nil, nil, &stack)
			if err != nil {
				return err
			}
			rules := apiclient.AsStringSlice(stack, "global_rules")
			if len(rules) == 0 {
				return apiclient.ValidateArgsErr("no global rules to remove")
			}

			removeIdx := -1
			if idx, err := strconv.Atoi(target); err == nil {
				if idx < 1 || idx > len(rules) {
					return apiclient.ValidateArgsErr(fmt.Sprintf("rule index %d out of range (1..%d)", idx, len(rules)))
				}
				removeIdx = idx - 1
			} else {
				for i, rule := range rules {
					if strings.EqualFold(strings.TrimSpace(rule), target) {
						removeIdx = i
						break
					}
				}
				if removeIdx < 0 {
					return apiclient.ValidateArgsErr(fmt.Sprintf("global rule not found: %q", target))
				}
			}

			removed := rules[removeIdx]
			updated := make([]string, 0, len(rules)-1)
			updated = append(updated, rules[:removeIdx]...)
			updated = append(updated, rules[removeIdx+1:]...)

			apply := !noApply
			if opts.dryRun {
				preview := map[string]any{
					"dry_run":         true,
					"action":          "rules.global.remove",
					"removed":         removed,
					"removed_index":   removeIdx + 1,
					"remaining_count": len(updated),
					"apply":           apply,
				}
				return opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] PUT /api/rules/global remove #%d %s (remaining=%d apply=%v)\n",
						removeIdx+1, removed, len(updated), apply)
					return nil
				})
			}

			body := map[string]any{
				"rules": updated,
				"apply": apply,
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPut, "/api/rules/global", nil, body, &res)
			if err != nil {
				return err
			}
			if err := opts.writeJSONOr(raw, func() error {
				saved := apiclient.AsStringSlice(res, "rules")
				fmt.Fprintf(opts.out, "removed global rule #%d (%s): remaining=%d reloaded=%v\n",
					removeIdx+1, removed, len(saved), apiclient.AsBool(res, "reloaded"))
				if re := apiclient.AsString(res, "reload_error"); re != "" {
					fmt.Fprintf(opts.out, "reload_error: %s\n", re)
				}
				return nil
			}); err != nil {
				return err
			}
			if re := apiclient.AsString(res, "reload_error"); re != "" {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "global rules reload failed: %s", re)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&noApply, "no-apply", false, "persist without reloading active kernel")
	return cmd
}

func newRulesGlobalRepairCmd(opts *cliOptions) *cobra.Command {
	var targetGroup string
	cmd := &cobra.Command{
		Use:   "repair",
		Short: "修复指向当前订阅不存在策略组的悬空全局规则（POST /api/rules/global/repair）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			if tg := strings.TrimSpace(targetGroup); tg != "" {
				body["target_group"] = tg
			}
			if opts.dryRun {
				body["dry_run"] = true
			}
			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/rules/global/repair", nil, body, &res)
			if err != nil {
				return err
			}
			if err := opts.writeJSONOr(raw, func() error {
				prefix := ""
				if opts.dryRun {
					prefix = "[dry-run] "
				}
				fmt.Fprintf(opts.out, "%srepaired=%d target_group=%s reloaded=%v\n",
					prefix,
					apiclient.AsInt(res, "repaired_count"),
					apiclient.AsString(res, "target_group"),
					apiclient.AsBool(res, "reloaded"),
				)
				if re := apiclient.AsString(res, "reload_error"); re != "" {
					fmt.Fprintf(opts.out, "reload_error: %s\n", re)
				}
				for _, w := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "  warning: %s\n", w)
				}
				return nil
			}); err != nil {
				return err
			}
			if re := apiclient.AsString(res, "reload_error"); re != "" {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "global rules repair reload failed: %s", re)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&targetGroup, "target-group", "", "override target proxy group for repaired rules")
	return cmd
}

/* --------------------------------------------------------------------------
   rules template --mode <preserve|starline_standard> [...]
   -------------------------------------------------------------------------- */

func newRulesTemplateCmd(opts *cliOptions) *cobra.Command {
	var (
		mode        string
		profileID   string
		mirror      string
		enableAI    bool
		enableDev   bool
		enableStrm  bool
		enableIM    bool
		enableAds   bool
		enableChina bool
		noApply     bool
	)
	cmd := &cobra.Command{
		Use:   "template",
		Short: "切换规则模板模式及托管模块开关（PUT /api/rules/template）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			normMode := strings.ToLower(strings.TrimSpace(mode))
			if normMode != "preserve" && normMode != "starline_standard" {
				return apiclient.ValidateArgsErr(fmt.Sprintf("invalid --mode %q (allowed: preserve, starline_standard)", mode))
			}

			body := map[string]any{
				"rule_template": normMode,
				"apply":         !noApply,
			}
			if cmd.Flags().Changed("profile") {
				pid := strings.TrimSpace(profileID)
				if pid != "" {
					body["profile_id"] = pid
				}
			}
			if cmd.Flags().Changed("mirror") {
				normMirror := strings.ToLower(strings.TrimSpace(mirror))
				if normMirror != "jsdelivr" && normMirror != "github" {
					return apiclient.ValidateArgsErr(fmt.Sprintf("invalid --mirror %q (allowed: jsdelivr, github)", mirror))
				}
				body["ruleset_mirror"] = normMirror
			}
			if cmd.Flags().Changed("ai") {
				body["enable_ai"] = enableAI
			}
			if cmd.Flags().Changed("dev") {
				body["enable_dev"] = enableDev
			}
			if cmd.Flags().Changed("streaming") {
				body["enable_streaming"] = enableStrm
			}
			if cmd.Flags().Changed("im") {
				body["enable_im"] = enableIM
			}
			if cmd.Flags().Changed("ads") {
				body["enable_ads_block"] = enableAds
			}
			if cmd.Flags().Changed("china-direct") {
				body["enable_china_direct"] = enableChina
			}

			if opts.dryRun {
				preview := map[string]any{
					"dry_run": true,
					"action":  "rules.template",
					"request": body,
				}
				return opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] PUT /api/rules/template mode=%s apply=%v\n", normMode, !noApply)
					return nil
				})
			}

			c, err := opts.client()
			if err != nil {
				return err
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPut, "/api/rules/template", nil, body, &res)
			if err != nil {
				return err
			}
			if err := opts.writeJSONOr(raw, func() error {
				tcfg := apiclient.AsMap(res, "template_config")
				fmt.Fprintf(opts.out, "updated rule template: profile=%s mode=%s reloaded=%v\n",
					apiclient.AsString(res, "profile_id"),
					apiclient.AsString(res, "rule_template"),
					apiclient.AsBool(res, "reloaded"),
				)
				if tcfg != nil {
					fmt.Fprintf(opts.out, "config: mirror=%s ai=%v dev=%v streaming=%v im=%v ads=%v china_direct=%v\n",
						apiclient.AsString(tcfg, "ruleset_mirror"),
						apiclient.AsBool(tcfg, "enable_ai"),
						apiclient.AsBool(tcfg, "enable_dev"),
						apiclient.AsBool(tcfg, "enable_streaming"),
						apiclient.AsBool(tcfg, "enable_im"),
						apiclient.AsBool(tcfg, "enable_ads_block"),
						apiclient.AsBool(tcfg, "enable_china_direct"),
					)
				}
				if re := apiclient.AsString(res, "reload_error"); re != "" {
					fmt.Fprintf(opts.out, "reload_error: %s\n", re)
				}
				for _, w := range apiclient.AsStringSlice(res, "warnings") {
					fmt.Fprintf(opts.out, "  warning: %s\n", w)
				}
				return nil
			}); err != nil {
				return err
			}
			if re := apiclient.AsString(res, "reload_error"); re != "" {
				return apiclient.ExitErr(apiclient.ExitValidationFail, "rule template reload failed: %s", re)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "", "rule template mode (preserve|starline_standard)")
	cmd.Flags().StringVar(&profileID, "profile", "", "target profile ID (defaults to active profile)")
	cmd.Flags().StringVar(&mirror, "mirror", "", "ruleset mirror (jsdelivr|github)")
	cmd.Flags().BoolVar(&enableAI, "ai", true, "enable managed AI module")
	cmd.Flags().BoolVar(&enableDev, "dev", true, "enable managed Dev module")
	cmd.Flags().BoolVar(&enableStrm, "streaming", true, "enable managed Streaming module")
	cmd.Flags().BoolVar(&enableIM, "im", true, "enable managed IM module")
	cmd.Flags().BoolVar(&enableAds, "ads", true, "enable managed Ads Block module")
	cmd.Flags().BoolVar(&enableChina, "china-direct", true, "enable managed China Direct module")
	cmd.Flags().BoolVar(&noApply, "no-apply", false, "persist without reloading active kernel")
	return cmd
}
