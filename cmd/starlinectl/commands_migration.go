package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

const (
	migrationRoot         = "/api/profiles/migration/"
	duplicateSubscription = "duplicate_subscription: check profile list and reuse the existing subscription"
)

type migrationImport struct {
	Path          string `json:"path"`
	Selection     string `json:"selection"`
	Activate      bool   `json:"activate"`
	Subscription  bool   `json:"subscription,omitempty"`
	LinkProfileID string `json:"link_profile_id,omitempty"`
}

type migrationPreview struct {
	Portable bool `json:"portable,omitempty"`
	Profiles []struct {
		Selection              string `json:"selection"`
		Name                   string `json:"name"`
		Current                bool   `json:"current"`
		HasScripts             bool   `json:"has_scripts"`
		Subscription           bool   `json:"subscription,omitempty"`
		UpdateIntervalMin      *int   `json:"update_interval_min,omitempty"`
		MatchingProfileID      string `json:"matching_profile_id,omitempty"`
		ExistingSubscriptionID string `json:"existing_subscription_id,omitempty"`
		HasOverride            bool   `json:"has_override,omitempty"`
		RouteCount             int    `json:"route_count,omitempty"`
	} `json:"profiles"`
	HasUnsupportedScripts bool `json:"has_unsupported_scripts"`
}

// Never echo an HTTP error body, which could contain a source path or YAML.
func migrationRequest(cmd *cobra.Command, opts *cliOptions, action string, body, result any) error {
	method := http.MethodPost
	if action == "sources" {
		method = http.MethodGet
	}
	var status int
	var raw []byte
	c, err := opts.client()
	if err == nil {
		status, raw, err = c.DoJSON(cmd.Context(), method, migrationRoot+action, nil, body, result)
	}
	if err == nil {
		return nil
	}
	if status == http.StatusLocked {
		return apiclient.ExitErr(apiclient.ExitValidationFail, "exit Starline Portable before migrating")
	}
	if status == http.StatusUnprocessableEntity {
		return apiclient.ExitErr(apiclient.ExitValidationFail, "verify the portable profile using the original Windows account")
	}
	if status == http.StatusConflict {
		var problem struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(raw, &problem) == nil && problem.Code == "duplicate_subscription" {
			return apiclient.ExitErr(apiclient.ExitValidationFail, duplicateSubscription)
		}
		return apiclient.ExitErr(apiclient.ExitValidationFail, "migration selection changed; preview the source again")
	}
	code := apiclient.ExitRuntimeErr
	var ce *apiclient.CLIError
	if errors.As(err, &ce) {
		code = ce.Code
	}
	if status == 0 {
		return apiclient.ExitErr(code, "migration %s failed; check the local daemon address and authentication", action)
	}
	return apiclient.ExitErr(code, "migration %s failed (HTTP status %d)", action, status)
}

func newMigrationCmd(opts *cliOptions) *cobra.Command {
	root := &cobra.Command{Use: "migration", Short: "发现、预览并迁移便携版或其他应用的配置"}
	root.AddCommand(&cobra.Command{
		Use: "sources", Short: "按需查找已知配置目录（结果包含本机路径）", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var res struct {
				Candidates []struct {
					Label           string `json:"label"`
					Path            string `json:"path"`
					HasProfilesYAML bool   `json:"has_profiles_yaml"`
				} `json:"candidates"`
			}
			if err := migrationRequest(cmd, opts, "sources", nil, &res); err != nil {
				return err
			}
			return opts.writeObj(res, func() error {
				fmt.Fprintf(opts.out, "sources: %d\n", len(res.Candidates))
				for _, v := range res.Candidates {
					fmt.Fprintf(opts.out, "%q path=%q profiles_yaml=%t\n", v.Label, v.Path, v.HasProfilesYAML)
				}
				return nil
			})
		},
	})
	var selection, linkID string
	var activate, subscription bool
	run := func(cmd *cobra.Command, args []string) error {
		path := strings.TrimSpace(args[0])
		if !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") || strings.ContainsAny(path, "\r\n") {
			return apiclient.ValidateArgsErr("expected an absolute local YAML file or configuration directory")
		}
		importing := cmd.Name() == "import"
		body := migrationImport{Path: path, Selection: selection, Activate: activate, Subscription: subscription, LinkProfileID: linkID}
		if importing {
			if _, err := hex.DecodeString(selection); len(selection) != 64 || err != nil {
				return apiclient.ValidateArgsErr("pass the exact --selection from migration preview")
			}
			if cmd.Flags().Changed("link-profile") && (!subscription || activate || strings.TrimSpace(linkID) == "" || strings.ContainsAny(linkID, "/\\:?\r\n")) {
				return apiclient.ValidateArgsErr("--link-profile requires the matching profile ID and --subscription without --activate")
			}
			if !opts.dryRun {
				if !opts.yes {
					return apiclient.ExitErr(apiclient.ExitConfirmRefused, "migration import requires --yes")
				}
				return importMigration(cmd, opts, body)
			}
		}
		var res migrationPreview
		if err := migrationRequest(cmd, opts, "preview", map[string]string{"path": path}, &res); err != nil {
			return err
		}
		for i := range res.Profiles {
			if strings.Contains(res.Profiles[i].Name, "://") {
				res.Profiles[i].Name = fmt.Sprintf("Profile %d", i+1)
			}
		}
		if importing {
			return body.dryRun(opts, res)
		}
		return opts.writeObj(res, func() error {
			fmt.Fprintf(opts.out, "profiles: %d unsupported_scripts=%t\n", len(res.Profiles), res.HasUnsupportedScripts)
			for _, p := range res.Profiles {
				if res.Portable {
					fmt.Fprintf(opts.out, "%q portable=true current=%t subscription=%t override=%t routes=%d selection=%s\n", p.Name, p.Current, p.Subscription, p.HasOverride, p.RouteCount, p.Selection)
					continue
				}
				fmt.Fprintf(opts.out, "%q current=%t scripts=%t subscription=%t", p.Name, p.Current, p.HasScripts, p.Subscription)
				if p.Subscription && p.UpdateIntervalMin != nil {
					fmt.Fprintf(opts.out, " update_interval_min=%d", *p.UpdateIntervalMin)
				}
				if p.MatchingProfileID != "" {
					fmt.Fprintf(opts.out, " matching_profile_id=%q", p.MatchingProfileID)
				}
				if p.ExistingSubscriptionID != "" {
					fmt.Fprintf(opts.out, " existing_subscription_id=%q", p.ExistingSubscriptionID)
				}
				fmt.Fprintf(opts.out, " selection=%s\n", p.Selection)
			}
			return nil
		})
	}
	root.AddCommand(&cobra.Command{Use: "preview <path>", Short: "只读预览星轨便携版目录、本地 YAML 或配置目录", Args: cobra.ExactArgs(1), RunE: run})
	imp := &cobra.Command{Use: "import <path>", Short: "导入预览中选定的一份配置（需 --yes）", Args: cobra.ExactArgs(1), RunE: run}
	imp.Flags().StringVar(&selection, "selection", "", "exact selection returned by preview")
	imp.Flags().BoolVar(&activate, "activate", false, "activate after import")
	imp.Flags().BoolVar(&subscription, "subscription", false, "keep the subscription source offered by a non-portable preview (default: copy a snapshot)")
	imp.Flags().StringVar(&linkID, "link-profile", "", "link --subscription to the matching_profile_id without reloading or activating")
	root.AddCommand(imp)
	return root
}

func (body migrationImport) dryRun(opts *cliOptions, res migrationPreview) error {
	for _, p := range res.Profiles {
		if p.Selection != body.Selection {
			continue
		}
		subscription, linkID := body.Subscription, body.LinkProfileID
		if subscription && res.Portable {
			return apiclient.ValidateArgsErr("portable migration already preserves subscriptions; omit --subscription")
		}
		if subscription && !p.Subscription {
			return apiclient.ExitErr(apiclient.ExitValidationFail, "selected profile has no verified subscription source")
		}
		if subscription && p.ExistingSubscriptionID != "" {
			return apiclient.ExitErr(apiclient.ExitValidationFail, duplicateSubscription)
		}
		if linkID != "" && p.MatchingProfileID != linkID {
			return apiclient.ExitErr(apiclient.ExitValidationFail, "selected profile no longer matches --link-profile; preview the source again")
		}
		remote := subscription || (res.Portable && p.Subscription)
		result := map[string]any{"dry_run": true, "action": "profile.migration.import", "activate": body.Activate, "selection": body.Selection, "subscription": remote, "has_unsupported_scripts": res.HasUnsupportedScripts}
		if remote && p.UpdateIntervalMin != nil {
			result["update_interval_min"] = *p.UpdateIntervalMin
		}
		if linkID != "" {
			result["link_profile_id"] = linkID
		}
		return opts.writeObj(result, func() error {
			if linkID != "" {
				fmt.Fprintf(opts.out, "[dry-run] link subscription to profile %q without reload\n", linkID)
				return nil
			}
			fmt.Fprintf(opts.out, "[dry-run] selection verified, subscription=%t activate=%t unsupported_scripts=%t\n", remote, body.Activate, res.HasUnsupportedScripts)
			return nil
		})
	}
	return apiclient.ExitErr(apiclient.ExitValidationFail, "migration selection changed; preview the source again")
}

func importMigration(cmd *cobra.Command, opts *cliOptions, body migrationImport) error {
	var res struct {
		Profile struct {
			ID                string `json:"id"`
			Kind              string `json:"kind,omitempty"`
			HasURL            bool   `json:"has_url,omitempty"`
			UpdateIntervalMin *int   `json:"update_interval_min,omitempty"`
		} `json:"profile"`
		Activated             bool   `json:"activated"`
		HasUnsupportedScripts bool   `json:"has_unsupported_scripts"`
		ReloadError           string `json:"reload_error"`
	}
	if err := migrationRequest(cmd, opts, "import", body, &res); err != nil {
		return err
	}
	if res.Profile.ID == "" {
		return apiclient.ExitErr(apiclient.ExitRuntimeErr, "missing imported profile ID; check profile list before retrying")
	}
	failed := res.ReloadError != "" || body.Activate && !res.Activated
	result := map[string]any{"profile": res.Profile, "activated": res.Activated, "has_unsupported_scripts": res.HasUnsupportedScripts, "activation_failed": failed}
	if body.LinkProfileID != "" {
		if res.Profile.ID != body.LinkProfileID {
			return apiclient.ExitErr(apiclient.ExitRuntimeErr, "unexpected linked profile ID; inspect profile list before retrying")
		}
		result["link_profile_id"] = body.LinkProfileID
	}
	if err := opts.writeObj(result, func() error {
		if body.LinkProfileID != "" {
			fmt.Fprintf(opts.out, "linked subscription: id=%q\n", res.Profile.ID)
			return nil
		}
		fmt.Fprintf(opts.out, "imported profile: id=%q subscription=%t activated=%t unsupported_scripts=%t\n", res.Profile.ID, res.Profile.HasURL, res.Activated, res.HasUnsupportedScripts)
		return nil
	}); err != nil {
		return err
	}
	if failed {
		return apiclient.ExitErr(apiclient.ExitValidationFail, "profile imported but activation failed; inspect the saved profile before retrying activation")
	}
	return nil
}
