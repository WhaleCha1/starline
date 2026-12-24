package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/config"
)

type cliOptions struct {
	addr      string
	tokenFile string
	jsonOut   bool
	window    string
	dryRun    bool
	yes       bool
	timeout   time.Duration

	out io.Writer
	err io.Writer
}

func envDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func newRootCmd(opts *cliOptions) *cobra.Command {
	if opts.out == nil {
		opts.out = os.Stdout
	}
	if opts.err == nil {
		opts.err = os.Stderr
	}

	root := &cobra.Command{
		Use:           "starlinectl",
		Short:         "Starline 控制面独立命令行客户端（纯 HTTP，无 GUI / 无 Mutex 冲突）",
		Long:          "starlinectl 为独立 console 子系统二进制，通过受 Bearer 鉴权的本地 HTTP API 控制和观测 Starline 守护进程。",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       config.Version,
	}

	root.SetOut(opts.out)
	root.SetErr(opts.err)

	pf := root.PersistentFlags()
	pf.StringVar(&opts.addr, "addr", envDefault("STARLINE_ADDR", "http://127.0.0.1:9099"), "starline daemon HTTP address")
	pf.StringVar(&opts.tokenFile, "token-file", envDefault("STARLINE_TOKEN_FILE", ""), "path to starline auth token file (overridden by STARLINE_AUTH_TOKEN)")
	pf.BoolVar(&opts.jsonOut, "json", false, "output structured JSON")
	pf.StringVar(&opts.window, "window", "24h", "observation window (e.g. 1h, 6h, 24h, 7d)")
	pf.BoolVar(&opts.dryRun, "dry-run", false, "preview action without mutating state")
	pf.BoolVar(&opts.yes, "yes", false, "confirm potentially disruptive actions")
	pf.DurationVar(&opts.timeout, "timeout", 30*time.Second, "HTTP request timeout")

	kernelCmd := newKernelCmd(opts)
	kernelCmd.AddCommand(newKernelUpgradeCmd(opts))

	root.AddCommand(
		// Core observability
		newStatusCmd(opts),
		newHealthCmd(opts),
		newRouteCmd(opts),
		newRoutingCmd(opts),
		newDropsCmd(opts),
		newTimelineCmd(opts),
		newActiveCmd(opts),
		newLogsCmd(opts),
		// Traffic & probe control
		newSwitchCmd(opts),
		newUnpinCmd(opts),
		newDelayCmd(opts),
		newKillCmd(opts),
		newProbeCmd(opts),
		newModeCmd(opts),
		// P2-A control plane
		newProfileCmd(opts),
		newOverrideCmd(opts),
		kernelCmd,
		newSysproxyCmd(opts),
		newRollbackCmd(opts),
		newExportDiagCmd(opts),
		newAssetsCmd(opts),
		// P2-B privileged service & TUN control
		newServiceCmd(opts),
		newTunCmd(opts),
	)

	return root
}

func (o *cliOptions) client() (*apiClient, error) {
	token, err := resolveClientToken(o.tokenFile)
	if err != nil {
		return nil, err
	}
	return newAPIClientWithToken(o.addr, o.timeout, token)
}

func (o *cliOptions) writeJSONOr(raw []byte, human func() error) error {
	if o.jsonOut {
		return printRawJSON(o.out, raw)
	}
	return human()
}

func (o *cliOptions) writeObj(v any, human func() error) error {
	if o.jsonOut {
		return printJSON(o.out, v)
	}
	return human()
}

func reportCLIError(w io.Writer, jsonOut bool, err error) int {
	code := ExitRuntimeErr
	msg := err.Error()
	if ce, ok := err.(*CLIError); ok {
		code = ce.Code
		msg = ce.Error()
	} else if strings.Contains(msg, "unknown command") || strings.Contains(msg, "unknown flag") || strings.Contains(msg, "accepts ") || strings.Contains(msg, "requires ") {
		code = ExitBadArgs
	}
	if jsonOut {
		_ = printJSON(w, map[string]any{
			"ok":        false,
			"exit_code": code,
			"error":     msg,
		})
	} else {
		_, _ = fmt.Fprintf(w, "error (exit %d): %s\n", code, msg)
	}
	return code
}
