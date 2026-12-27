package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/apiclient"
)

type kernelSetup struct {
	State       string `json:"state"`
	Mode        string `json:"mode"`
	Portable    bool   `json:"portable"`
	CanInstall  bool   `json:"can_install"`
	Version     string `json:"version"`
	ArchiveName string `json:"archive_name"`
	SHA256      string `json:"sha256"`
	DownloadURL string `json:"download_url"`
}

func newKernelSetupCmd(opts *cliOptions) *cobra.Command {
	return &cobra.Command{
		Use: "setup", Short: "检查 Mihomo 内核与服务是否就绪，查看支持的内核压缩包", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return opts.kernelSetupRequest(cmd, false, "")
		},
	}
}

func newKernelInstallCmd(opts *cliOptions) *cobra.Command {
	var archive string
	cmd := &cobra.Command{
		Use: "install", Short: "初次安装指定版本的 Mihomo 内核，不启动内核或安装服务（需 --yes）", Args: cobra.NoArgs,
		Example: "  starlinectl kernel install --dry-run --json\n  starlinectl kernel install --yes\n  starlinectl kernel install --archive .\\mihomo.zip --yes",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("archive") && strings.TrimSpace(archive) == "" {
				return apiclient.ValidateArgsErr("--archive requires a local ZIP file")
			}
			if !opts.dryRun && !opts.yes {
				return apiclient.ExitErr(apiclient.ExitConfirmRefused, "kernel install requires --yes")
			}
			return opts.kernelSetupRequest(cmd, true, archive)
		},
	}
	cmd.Flags().StringVar(&archive, "archive", "", "local ZIP matching kernel setup SHA-256 (offline, up to 32 MiB)")
	return cmd
}

func (o *cliOptions) kernelSetupRequest(cmd *cobra.Command, install bool, archive string) error {
	// Keep the longer download timeout local to this action.
	clientOpts := *o
	if install && !o.dryRun && !cmd.Flags().Changed("timeout") {
		clientOpts.timeout = 4 * time.Minute
	}
	c, err := clientOpts.client()
	if err != nil {
		return err
	}
	var setup kernelSetup
	var raw []byte
	switch {
	case !install || o.dryRun:
		_, raw, err = c.DoJSON(cmd.Context(), http.MethodGet, "/api/kernel/setup", nil, nil, &setup)
	case archive == "":
		_, raw, err = c.DoJSON(cmd.Context(), http.MethodPost, "/api/kernel/install", nil, struct{}{}, &setup)
	default:
		// Reject special files before opening (a FIFO could block indefinitely).
		if info, statErr := os.Stat(archive); statErr != nil || !info.Mode().IsRegular() {
			return apiclient.ValidateArgsErr("--archive must be a regular file")
		}
		file, openErr := os.Open(archive)
		if openErr != nil {
			return apiclient.ValidateArgsErr("cannot open --archive as a local ZIP file")
		}
		defer file.Close()
		info, statErr := file.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			return apiclient.ValidateArgsErr("--archive must be a regular file")
		}
		raw, err = c.UploadZIP(cmd.Context(), "/api/kernel/install", file, info.Size(), &setup)
	}
	if err != nil {
		return err
	}
	if setup.State == "" {
		return apiclient.ExitErr(apiclient.ExitRuntimeErr, "kernel setup state unavailable; check daemon version and run doctor")
	}
	show := func() error {
		fmt.Fprintf(o.out, "state=%s mode=%s portable=%t can_install=%t\n", setup.State, setup.Mode, setup.Portable, setup.CanInstall)
		if setup.ArchiveName != "" {
			fmt.Fprintf(o.out, "package: %s %s\nsha256: %s\nsource: %s\n", setup.Version, setup.ArchiveName, setup.SHA256, setup.DownloadURL)
		}
		return nil
	}
	if install && o.dryRun {
		source := "download"
		if archive != "" {
			source = "archive"
		}
		return o.writeObj(map[string]any{"dry_run": true, "action": "kernel.install", "source": source, "kernel_setup": setup}, func() error {
			fmt.Fprintf(o.out, "[dry-run] kernel install source=%s (setup check only)\n", source)
			return show()
		})
	}
	return o.writeJSONOr(raw, show)
}
