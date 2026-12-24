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

	serveCfg serveOptions
}

type serveOptions struct {
	noTray bool
	open   bool
	silent bool
	cfg    config.Config
}

func envDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func newRootCmd(opts *cliOptions, serveFn func(*cobra.Command, *cliOptions) error) *cobra.Command {
	if opts.out == nil {
		opts.out = os.Stdout
	}
	if opts.err == nil {
		opts.err = os.Stderr
	}
	opts.serveCfg.cfg = config.DefaultConfig()

	root := &cobra.Command{
		Use:           "starline",
		Short:         "Clash Verge / Mihomo 长连接观测与控制工作台",
		Long:          "starline 单一二进制：无参数或 `serve` 启动守护进程与托盘/Web 工作台；其余子命令为纯 HTTP 薄客户端（不抢占 Mutex、不直开 SQLite）。",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       config.Version,
		RunE: func(cmd *cobra.Command, args []string) error {
			return serveFn(cmd, opts)
		},
	}

	root.SetOut(opts.out)
	root.SetErr(opts.err)

	// Global thin-client flags.
	pf := root.PersistentFlags()
	pf.StringVar(&opts.addr, "addr", envDefault("STARLINE_ADDR", "http://127.0.0.1:9099"), "starline daemon HTTP address")
	pf.StringVar(&opts.tokenFile, "token-file", envDefault("STARLINE_TOKEN_FILE", ""), "path to starline auth token file (overridden by STARLINE_AUTH_TOKEN)")
	pf.BoolVar(&opts.jsonOut, "json", false, "output structured JSON")
	pf.StringVar(&opts.window, "window", "24h", "observation window (e.g. 1h, 6h, 24h, 7d)")
	pf.BoolVar(&opts.dryRun, "dry-run", false, "preview action without mutating state")
	pf.BoolVar(&opts.yes, "yes", false, "confirm potentially disruptive actions")
	pf.DurationVar(&opts.timeout, "timeout", 15*time.Second, "HTTP request timeout")

	// Register serve flags on root as well so `starline --no-tray` works directly.
	bindServeFlags(root.Flags(), &opts.serveCfg)

	serveCmd := &cobra.Command{
		Use:   "serve",
		Short: "启动 starline 守护进程（默认 127.0.0.1:9099）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return serveFn(cmd, opts)
		},
	}
	bindServeFlags(serveCmd.Flags(), &opts.serveCfg)

	root.AddCommand(
		serveCmd,
		newStatusCmd(opts),
		newRouteCmd(opts),
		newRoutingCmd(opts),
		newDropsCmd(opts),
		newTimelineCmd(opts),
		newActiveCmd(opts),
		newLogsCmd(opts),
		newSwitchCmd(opts),
		newUnpinCmd(opts),
		newDelayCmd(opts),
		newKillCmd(opts),
		newProbeCmd(opts),
		newValidateCmd(opts),
		newConfigCmd(opts),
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

func bindServeFlags(fs interface {
	StringVar(p *string, name string, value string, usage string)
	BoolVar(p *bool, name string, value bool, usage string)
	DurationVar(p *time.Duration, name string, value time.Duration, usage string)
	IntVar(p *int, name string, value int, usage string)
	Int64Var(p *int64, name string, value int64, usage string)
}, s *serveOptions) {
	c := &s.cfg
	fs.BoolVar(&s.noTray, "no-tray", false, "disable Windows system tray icon (headless/automation)")
	fs.BoolVar(&s.open, "open", false, "open Edge/Chrome --app= dashboard window on start (automatic in tray mode unless --silent)")
	fs.BoolVar(&s.silent, "silent", false, "start minimized to system tray without opening the dashboard window")
	fs.BoolVar(&c.AllowDevCORS, "allow-dev-cors", c.AllowDevCORS, "allow localhost:5173 dev CORS origins")
	fs.BoolVar(&c.Portable, "portable", c.Portable, "store data and run files alongside the executable")
	fs.StringVar(&c.ProfilePath, "profile", c.ProfilePath, "optional path to starline.profile.yaml")
	fs.StringVar(&c.ListenAddr, "listen", c.ListenAddr, "HTTP listen address (must be loopback)")
	fs.StringVar(&c.MihomoURL, "mihomo-url", c.MihomoURL, "Mihomo external controller URL")
	fs.StringVar(&c.ProxyURL, "proxy-url", c.ProxyURL, "local HTTP proxy URL used by silent idle probes")
	fs.StringVar(&c.ClashConfigPath, "clash-config", c.ClashConfigPath, "path to Clash/Mihomo YAML for reading controller secret")
	fs.StringVar(&c.ClashProfilesDir, "clash-dir", c.ClashProfilesDir, "path to Clash/Mihomo data directory")
	fs.StringVar(&c.RepoConfigPath, "repo-config", c.RepoConfigPath, "optional path to local Mihomo YAML config")
	fs.StringVar(&c.MihomoExePath, "mihomo-exe", c.MihomoExePath, "optional path to mihomo binary for syntax validation (-t)")
	fs.StringVar(&c.ValidateScriptPath, "validate-script", c.ValidateScriptPath, "optional path to custom validation script")
	fs.StringVar(&c.DeployScriptPath, "deploy-script", c.DeployScriptPath, "optional path to custom deploy script")
	fs.StringVar(&c.Secret, "secret", c.Secret, "Mihomo controller bearer secret override (never logged)")
	fs.StringVar(&c.DBPath, "db", c.DBPath, "SQLite database path")
	fs.StringVar(&c.LogDir, "log-dir", c.LogDir, "structured JSONL log directory")
	fs.StringVar(&c.LogLevel, "log-level", c.LogLevel, "initial log level (debug|info|warn|error)")
	fs.StringVar(&c.AgyLogDir, "agy-log-dir", c.AgyLogDir, "optional external CLI log directory (read-only)")
	fs.StringVar(&c.WebDistDir, "web-dist", c.WebDistDir, "optional path to frontend dist directory")
	fs.DurationVar(&c.PollInterval, "poll-interval", c.PollInterval, "Mihomo /connections poll interval")
	fs.DurationVar(&c.ProxyInterval, "proxy-interval", c.ProxyInterval, "Mihomo /proxies health snapshot interval")
	fs.DurationVar(&c.AgyPollInterval, "agy-interval", c.AgyPollInterval, "external CLI log tail interval")
	fs.IntVar(&c.AgyInitialFiles, "agy-files", c.AgyInitialFiles, "number of most recent log files to tail")
	fs.Int64Var(&c.AgyMaxBackfillKB, "agy-backfill-kb", c.AgyMaxBackfillKB, "max KB read per file on initial backfill (0 = unlimited)")
}

func validateArgsErr(msg string) error {
	return &CLIError{Code: ExitBadArgs, Msg: msg}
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
