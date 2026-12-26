package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
	"starline/internal/config"
)

var validateCountRE = regexp.MustCompile(`PASS:\s*(\d+)\s*\|\s*WARN:\s*(\d+)\s*\|\s*FAIL:\s*(\d+)`)

func callConfigCheck(ctx context.Context, c *apiclient.Client) (map[string]any, []byte, bool, error) {
	var res map[string]any
	status, raw, apiErr := c.DoJSON(ctx, http.MethodPost, "/api/config/check", nil, map[string]any{}, &res)
	if apiErr == nil {
		return res, raw, false, nil
	}
	if status == http.StatusTooManyRequests && len(bytes.TrimSpace(raw)) > 0 {
		var cached map[string]any
		if json.Unmarshal(raw, &cached) == nil {
			if _, ok := cached["mihomo_syntax_ok"]; ok {
				return cached, raw, true, nil
			}
		}
	}
	return nil, raw, false, apiErr
}

func newValidateCmd(opts *cliOptions) *cobra.Command {
	var live bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "校验配置语法、脚本不变量与（可选）实时规则一致性",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				if live {
					return err
				}
				var ce *apiclient.CLIError
				if !errors.As(err, &ce) || ce.Code != apiclient.ExitAuthFail {
					return err
				}
				probeClient, perr := apiclient.NewWithToken(opts.addr, opts.timeout, "")
				if perr != nil {
					return err
				}
				_, _, _, probeAPIErr := callConfigCheck(cmd.Context(), probeClient)
				var pce *apiclient.CLIError
				if !errors.As(probeAPIErr, &pce) || pce.Code != apiclient.ExitUnreachable {
					return err
				}
				offline, offErr := runOfflineValidate(cmd.Context(), opts.serveCfg.cfg)
				if offErr != nil {
					return offErr
				}
				return handleCheckOutput(opts, offline, nil, false)
			}
			res, raw, cooldown, apiErr := callConfigCheck(cmd.Context(), c)
			if apiErr == nil {
				return handleCheckOutput(opts, res, raw, cooldown)
			}
			if live {
				return apiErr
			}
			var ce *apiclient.CLIError
			if errors.As(apiErr, &ce) && ce.Code != apiclient.ExitUnreachable {
				return apiErr
			}
			// Offline fallback: run mihomo -t and optional custom validator script directly.
			// Never acquires daemon Mutex, never opens SQLite, never leaks raw stdout/stderr.
			offline, offErr := runOfflineValidate(cmd.Context(), opts.serveCfg.cfg)
			if offErr != nil {
				return offErr
			}
			return handleCheckOutput(opts, offline, nil, false)
		},
	}
	cmd.Flags().BoolVar(&live, "live", false, "require live starline daemon check (no offline fallback)")
	return cmd
}

func runOfflineValidate(ctx context.Context, cfg config.Config) (map[string]any, error) {
	if err := config.ResolvePathsAndSecrets(&cfg); err != nil {
		return nil, apiclient.WrapExitErr(apiclient.ExitValidationFail, "resolve config paths", err)
	}
	result := map[string]any{
		"mode":             "offline",
		"mihomo_syntax_ok": false,
		"validator_ok":     false,
		"pass_count":       0,
		"warn_count":       0,
		"fail_count":       0,
	}

	vCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	// 1. Mihomo syntax check (no TUN, no port binding).
	if cfg.MihomoExePath != "" && cfg.ClashProfilesDir != "" && cfg.RepoConfigPath != "" {
		cmd := exec.CommandContext(vCtx, cfg.MihomoExePath, "-t", "-d", cfg.ClashProfilesDir, "-f", cfg.RepoConfigPath)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err == nil {
			result["mihomo_syntax_ok"] = true
		} else {
			result["mihomo_syntax_error"] = "syntax test failed"
		}
	} else {
		result["mihomo_syntax_error"] = "mihomo executable or config paths missing"
	}

	// 2. Optional custom validation script (--skip-fetch; never echo raw output).
	if cfg.ValidateScriptPath != "" {
		py := "python"
		if _, err := exec.LookPath(py); err != nil {
			py = "python3"
		}
		cmd := exec.CommandContext(vCtx, py, cfg.ValidateScriptPath, "--skip-fetch")
		cmd.Dir = filepath.Dir(filepath.Dir(cfg.ValidateScriptPath))
		if _, err := os.Stat(cmd.Dir); err != nil {
			cmd.Dir = ""
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		runErr := cmd.Run()
		if m := validateCountRE.FindStringSubmatch(out.String()); len(m) == 4 {
			p, _ := strconv.Atoi(m[1])
			w, _ := strconv.Atoi(m[2])
			f, _ := strconv.Atoi(m[3])
			result["pass_count"] = p
			result["warn_count"] = w
			result["fail_count"] = f
		}
		if runErr == nil && apiclient.AsInt(result, "fail_count") == 0 {
			result["validator_ok"] = true
		}
	} else {
		result["validator_status"] = "skipped"
	}

	return result, nil
}

func handleCheckOutput(opts *cliOptions, res map[string]any, raw []byte, cooldown bool) error {
	syntaxOK := apiclient.AsBool(res, "mihomo_syntax_ok")
	validatorOK := apiclient.AsBool(res, "validator_ok")
	validatorSkipped := strings.EqualFold(apiclient.AsString(res, "validator_status"), "skipped")
	failCount := apiclient.AsInt(res, "fail_count")
	passed := syntaxOK && (validatorOK || validatorSkipped) && failCount == 0

	var err error
	if opts.jsonOut && len(raw) > 0 {
		err = apiclient.PrintRawJSON(opts.out, raw)
	} else if opts.jsonOut {
		err = apiclient.PrintJSON(opts.out, res)
	} else {
		if cooldown {
			if cd := apiclient.AsInt(res, "cooldown_s"); cd > 0 {
				fmt.Fprintf(opts.err, "note: config check cooldown active (%ds remaining); showing cached result\n", cd)
			} else {
				fmt.Fprintln(opts.err, "note: config check cooldown active; showing cached result")
			}
		}
		fmt.Fprintf(opts.out, "config check: mihomo_syntax_ok=%v validator_ok=%v PASS=%d WARN=%d FAIL=%d\n",
			syntaxOK, validatorOK, apiclient.AsInt(res, "pass_count"), apiclient.AsInt(res, "warn_count"), failCount)
		for _, it := range apiclient.AsSlice(res, "invariants") {
			if m, ok := it.(map[string]any); ok {
				status := apiclient.AsString(m, "status")
				if status == "" {
					status = apiclient.AsString(m, "level")
				}
				fmt.Fprintf(opts.out, "  [%-4s] %-24s %s\n", status, apiclient.AsString(m, "name"), apiclient.AsString(m, "detail"))
			}
		}
		if diff := apiclient.AsMap(res, "rule_diff"); diff != nil {
			fmt.Fprintf(opts.out, "live_vs_repo_rule_diff: live=%d repo=%d\n",
				apiclient.AsInt(diff, "live_count"), apiclient.AsInt(diff, "repo_count"))
		} else if n, ok := apiclient.AsFloat(res, "live_vs_repo_rule_diff"); ok && n > 0 {
			fmt.Fprintf(opts.out, "live_vs_repo_rule_diff: %.0f\n", n)
		}
	}
	if err != nil {
		return err
	}
	if !passed {
		return apiclient.ExitErr(apiclient.ExitValidationFail, "configuration validation failed (syntax=%v, validator=%v, fail_count=%d)", syntaxOK, validatorOK, failCount)
	}
	return nil
}

func newConfigCmd(opts *cliOptions) *cobra.Command {
	cfgCmd := &cobra.Command{
		Use:   "config",
		Short: "配置检查、模式切换与受控远端订阅发布",
	}
	cfgCmd.AddCommand(
		newConfigCheckCmd(opts),
		newConfigModeCmd(opts),
		newConfigPublishCmd(opts),
	)
	return cfgCmd
}

func newConfigCheckCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "调用守护进程执行配置语法与不变量检查",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := opts.client()
			if err != nil {
				return err
			}
			res, raw, cooldown, err := callConfigCheck(cmd.Context(), c)
			if err != nil {
				return err
			}
			return handleCheckOutput(opts, res, raw, cooldown)
		},
	}
}

func newConfigModeCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "mode <rule|global|direct>",
		Short: "切换 Mihomo 运行模式（rule | global | direct）",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return apiclient.ValidateArgsErr("expected single mode argument: rule | global | direct")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := strings.ToLower(strings.TrimSpace(args[0]))
			switch mode {
			case "rule", "global", "direct":
			default:
				return apiclient.ValidateArgsErr(fmt.Sprintf("invalid mode %q (allowed: rule, global, direct)", args[0]))
			}
			if opts.dryRun {
				preview := map[string]any{"dry_run": true, "action": "mode", "mode": mode}
				return opts.writeObj(preview, func() error {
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

func newConfigPublishCmd(opts *cliOptions) *cobra.Command {
	var skipFetch bool
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "受控发布远端订阅（强制校验通过 + 需 --yes）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.dryRun {
				c, err := opts.client()
				if err != nil {
					return err
				}
				checkRes, _, _, err := callConfigCheck(cmd.Context(), c)
				if err != nil {
					return err
				}
				ready := apiclient.AsBool(checkRes, "mihomo_syntax_ok") && apiclient.AsBool(checkRes, "validator_ok") && apiclient.AsInt(checkRes, "fail_count") == 0
				preview := map[string]any{
					"dry_run":    true,
					"action":     "publish",
					"skip_fetch": skipFetch,
					"ready":      ready,
					"check":      checkRes,
				}
				if err := opts.writeObj(preview, func() error {
					fmt.Fprintf(opts.out, "[dry-run] publish ready=%v skip_fetch=%v (PASS=%d WARN=%d FAIL=%d)\n",
						ready, skipFetch, apiclient.AsInt(checkRes, "pass_count"), apiclient.AsInt(checkRes, "warn_count"), apiclient.AsInt(checkRes, "fail_count"))
					return nil
				}); err != nil {
					return err
				}
				if !ready {
					return apiclient.ExitErr(apiclient.ExitValidationFail, "publish pre-check failed")
				}
				return nil
			}

			if !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "config publish modifies remote subscription and requires --yes")
			}

			c, err := opts.client()
			if err != nil {
				return err
			}
			body := map[string]any{
				"confirm":    "publish",
				"skip_fetch": skipFetch,
			}
			var res map[string]any
			_, raw, err := c.DoJSON(cmd.Context(), http.MethodPost, "/api/config/publish", nil, body, &res)
			if err != nil {
				return err
			}
			return opts.writeJSONOr(raw, func() error {
				fmt.Fprintf(opts.out, "published: ok=%v HTTP %d, %d bytes, %d rules (audit_id=%v)\n",
					apiclient.AsBool(res, "ok"), apiclient.AsInt(res, "http_status"), apiclient.AsInt(res, "bytes"), apiclient.AsInt(res, "rule_count"), res["audit_id"])
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&skipFetch, "skip-fetch", true, "pass -SkipFetch to configured deploy script")
	return cmd
}
