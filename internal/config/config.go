package config

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"starline/internal/yamlguard"
)

const Version = "0.2.0"

// Config holds runtime configuration for starline.
// Secret is strictly in-memory and must never be logged or serialized.
type Config struct {
	ListenAddr         string
	MihomoURL          string
	ProxyURL           string
	ProfilePath        string
	Profile            Profile
	ProfileLoaded      bool
	ClashConfigPath    string
	ClashProfilesDir   string
	RepoConfigPath     string
	MihomoExePath      string
	ValidateScriptPath string
	DeployScriptPath   string
	Secret             string
	DataDir            string
	RunDir             string
	TokenFile          string
	AuthToken          string
	AllowDevCORS       bool
	Portable           bool
	DBPath             string
	LogDir             string
	LogLevel           string
	AgyLogDir          string
	WebDistDir         string
	PollInterval       time.Duration
	ProxyInterval      time.Duration
	AgyPollInterval    time.Duration
	AgyInitialFiles    int
	AgyMaxBackfillKB   int64
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func exeDirectory() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		return filepath.Dir(exe)
	}
	return ""
}

// isPortableMode detects portable mode from STARLINE_PORTABLE=1 or a portable.flag
// file placed next to the running executable.
func isPortableMode() bool {
	if envBool("STARLINE_PORTABLE") {
		return true
	}
	if dir := exeDirectory(); dir != "" {
		if st, err := os.Stat(filepath.Join(dir, "portable.flag")); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func defaultDataDirForMode(portable bool) string {
	if portable {
		if dir := exeDirectory(); dir != "" {
			return filepath.Join(dir, "data")
		}
		return "data"
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		return filepath.Join(localAppData, "starline")
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		return filepath.Join(cfgDir, "starline")
	}
	return "data"
}

// DefaultDataDir returns the default per-user data directory for starline:
// %LOCALAPPDATA%\starline on Windows (or os.UserConfigDir()/starline on other OSes).
// When portable mode is enabled via STARLINE_PORTABLE=1 or portable.flag next to
// the executable, it falls back to <exeDir>/data.
func DefaultDataDir() string {
	return defaultDataDirForMode(isPortableMode())
}

// DefaultRunDir returns the default runtime state directory under dataDir.
func DefaultRunDir(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = DefaultDataDir()
	}
	return filepath.Join(dataDir, "run")
}

// DefaultTokenFile returns the default control token file path under runDir.
func DefaultTokenFile(runDir string) string {
	if strings.TrimSpace(runDir) == "" {
		runDir = DefaultRunDir(DefaultDataDir())
	}
	return filepath.Join(runDir, "control.token")
}

func defaultDBPath() string {
	return filepath.Join(DefaultDataDir(), "starline.db")
}

func defaultLogDir(dbPath string) string {
	dir := filepath.Dir(dbPath)
	parent := filepath.Dir(dir)
	if strings.EqualFold(filepath.Base(dir), "data") && parent != "" && parent != "." {
		return filepath.Join(parent, "logs")
	}
	return filepath.Join(dir, "logs")
}

// DefaultConfig returns a generic Config populated only from environment overrides.
// No personal paths, group names, airport names, or scripts are hardcoded.
func DefaultConfig() Config {
	portable := isPortableMode()
	dataDir := envOr("STARLINE_DATA_DIR", defaultDataDirForMode(portable))
	runDir := envOr("STARLINE_RUN_DIR", DefaultRunDir(dataDir))
	tokenFile := envOr("STARLINE_TOKEN_FILE", DefaultTokenFile(runDir))
	dbPath := envOr("STARLINE_DB", filepath.Join(dataDir, "starline.db"))
	return Config{
		ListenAddr:         envOr("STARLINE_LISTEN", "127.0.0.1:9099"),
		MihomoURL:          envOr("STARLINE_MIHOMO_URL", "http://127.0.0.1:9097"),
		ProxyURL:           envOr("STARLINE_PROXY_URL", "http://127.0.0.1:7897"),
		ProfilePath:        DiscoverProfilePath(),
		ClashConfigPath:    envOr("STARLINE_CLASH_CONFIG", ""),
		ClashProfilesDir:   envOr("STARLINE_CLASH_DIR", ""),
		RepoConfigPath:     envOr("STARLINE_REPO_CONFIG", ""),
		MihomoExePath:      envOr("STARLINE_MIHOMO_EXE", ""),
		ValidateScriptPath: envOr("STARLINE_VALIDATE_SCRIPT", ""),
		DeployScriptPath:   envOr("STARLINE_DEPLOY_SCRIPT", ""),
		Secret:             firstEnv("STARLINE_MIHOMO_SECRET", "STARLINE_SECRET"),
		DataDir:            dataDir,
		RunDir:             runDir,
		TokenFile:          tokenFile,
		AuthToken:          strings.TrimSpace(os.Getenv("STARLINE_AUTH_TOKEN")),
		AllowDevCORS:       envBool("STARLINE_DEV_CORS"),
		Portable:           portable,
		DBPath:             dbPath,
		LogDir:             envOr("STARLINE_LOG_DIR", defaultLogDir(dbPath)),
		LogLevel:           envOr("STARLINE_LOG_LEVEL", "info"),
		AgyLogDir:          envOr("STARLINE_AGY_LOG_DIR", ""),
		WebDistDir:         envOr("STARLINE_WEB_DIST", ""),
		PollInterval:       time.Second,
		ProxyInterval:      60 * time.Second,
		AgyPollInterval:    3 * time.Second,
		AgyInitialFiles:    12,
		AgyMaxBackfillKB:   2048,
	}
}

// ApplyProfile applies non-empty profile fields to cfg where cfg does not already
// carry an explicit override (flag/env).
func ApplyProfile(cfg *Config, p Profile) {
	cfg.Profile = p
	cfg.ProfileLoaded = true

	if (cfg.MihomoURL == "" || cfg.MihomoURL == "http://127.0.0.1:9097") && os.Getenv("STARLINE_MIHOMO_URL") == "" && p.Mihomo.ControllerURL != "" {
		cfg.MihomoURL = p.Mihomo.ControllerURL
	}
	if (cfg.ProxyURL == "" || cfg.ProxyURL == "http://127.0.0.1:7897") && os.Getenv("STARLINE_PROXY_URL") == "" && p.Mihomo.ProxyURL != "" {
		cfg.ProxyURL = p.Mihomo.ProxyURL
	}
	if cfg.ClashConfigPath == "" && p.Mihomo.SecretFile != "" {
		cfg.ClashConfigPath = p.Mihomo.SecretFile
	}
	if cfg.ClashProfilesDir == "" && p.Mihomo.ProfilesDir != "" {
		cfg.ClashProfilesDir = p.Mihomo.ProfilesDir
	}
	if cfg.MihomoExePath == "" && p.Mihomo.MihomoExePath != "" {
		cfg.MihomoExePath = p.Mihomo.MihomoExePath
	}
	if cfg.RepoConfigPath == "" && p.Config.RepoConfigPath != "" {
		cfg.RepoConfigPath = p.Config.RepoConfigPath
	}
	if cfg.ValidateScriptPath == "" && p.Config.ValidateScript != "" {
		cfg.ValidateScriptPath = p.Config.ValidateScript
	}
	if cfg.DeployScriptPath == "" && p.Config.DeployScript != "" {
		cfg.DeployScriptPath = p.Config.DeployScript
	}
	if cfg.AgyLogDir == "" {
		for _, t := range p.LogTailers {
			if (t.Kind == "" || strings.EqualFold(t.Kind, "agy_cli")) && t.Dir != "" {
				cfg.AgyLogDir = t.Dir
				break
			}
		}
	}
}

// ResolvePathsAndSecrets loads an optional profile YAML, normalizes URLs/intervals,
// and resolves the controller secret strictly from explicit configuration
// (env, flag, --clash-config, or profile.mihomo.secret_file). It never blindly
// scans the filesystem for *clash* config files.
func ResolvePathsAndSecrets(cfg *Config) error {
	if !cfg.ProfileLoaded {
		pPath := strings.TrimSpace(cfg.ProfilePath)
		if pPath == "" {
			pPath = DiscoverProfilePath()
		}
		if pPath != "" {
			if st, err := os.Stat(pPath); err == nil && !st.IsDir() {
				p, err := LoadProfile(pPath)
				if err != nil {
					return err
				}
				cfg.ProfilePath = pPath
				ApplyProfile(cfg, p)
			} else if strings.TrimSpace(cfg.ProfilePath) != "" {
				return fmt.Errorf("profile file not found: %s", pPath)
			}
		}
	}

	cfg.MihomoURL = strings.TrimRight(strings.TrimSpace(cfg.MihomoURL), "/")
	cfg.ProxyURL = strings.TrimRight(strings.TrimSpace(cfg.ProxyURL), "/")
	if cfg.PollInterval < 250*time.Millisecond {
		cfg.PollInterval = time.Second
	}
	if cfg.ProxyInterval < 5*time.Second {
		cfg.ProxyInterval = 60 * time.Second
	}
	if cfg.AgyPollInterval < 500*time.Millisecond {
		cfg.AgyPollInterval = 3 * time.Second
	}
	if cfg.AgyInitialFiles < 1 {
		cfg.AgyInitialFiles = 12
	}
	if cfg.LogDir == "" {
		cfg.LogDir = defaultLogDir(cfg.DBPath)
	}
	if strings.TrimSpace(cfg.LogLevel) == "" {
		cfg.LogLevel = "info"
	}
	if cfg.Secret == "" {
		secretFile := strings.TrimSpace(cfg.ClashConfigPath)
		if secretFile != "" {
			secret, err := ReadClashSecret(secretFile)
			if err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("read clash secret from %s: %w", secretFile, err)
			}
			cfg.Secret = secret
		}
	}
	if cfg.ClashProfilesDir == "" && cfg.ClashConfigPath != "" {
		cfg.ClashProfilesDir = filepath.Dir(cfg.ClashConfigPath)
	}

	if cfg.WebDistDir == "" {
		cfg.WebDistDir = DiscoverWebDist()
	}
	return nil
}

// Load parses flags and environment variables, then loads any optional profile
// and resolves the Mihomo controller secret.
func Load(args []string) (Config, error) {
	fs := flag.NewFlagSet("starline", flag.ContinueOnError)
	cfg := DefaultConfig()

	fs.StringVar(&cfg.ProfilePath, "profile", cfg.ProfilePath, "Optional path to starline.profile.yaml")
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	fs.StringVar(&cfg.MihomoURL, "mihomo-url", cfg.MihomoURL, "Mihomo external controller URL")
	fs.StringVar(&cfg.ProxyURL, "proxy-url", cfg.ProxyURL, "Local HTTP proxy URL used by silent idle probes")
	fs.StringVar(&cfg.ClashConfigPath, "clash-config", cfg.ClashConfigPath, "Path to Clash/Mihomo YAML for reading controller secret")
	fs.StringVar(&cfg.RepoConfigPath, "repo-config", cfg.RepoConfigPath, "Optional path to local Mihomo YAML for read-only metadata")
	fs.StringVar(&cfg.MihomoExePath, "mihomo-exe", cfg.MihomoExePath, "Optional path to mihomo binary for syntax check (-t)")
	fs.StringVar(&cfg.ValidateScriptPath, "validate-script", cfg.ValidateScriptPath, "Optional path to custom validation script")
	fs.StringVar(&cfg.DeployScriptPath, "deploy-script", cfg.DeployScriptPath, "Optional path to custom deploy script")
	fs.StringVar(&cfg.Secret, "secret", cfg.Secret, "Mihomo controller bearer secret override (never logged)")
	fs.StringVar(&cfg.TokenFile, "token-file", cfg.TokenFile, "Path to control plane bearer token file")
	fs.BoolVar(&cfg.AllowDevCORS, "allow-dev-cors", cfg.AllowDevCORS, "Allow local development CORS origins")
	fs.BoolVar(&cfg.Portable, "portable", cfg.Portable, "Store data/run/logs next to executable (portable mode)")
	fs.StringVar(&cfg.DBPath, "db", cfg.DBPath, "SQLite database path")
	fs.StringVar(&cfg.LogDir, "log-dir", cfg.LogDir, "Structured JSONL log directory")
	fs.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "Log level (debug|info|warn|error)")
	fs.StringVar(&cfg.AgyLogDir, "agy-log-dir", cfg.AgyLogDir, "Optional external CLI log directory (read-only)")
	fs.StringVar(&cfg.WebDistDir, "web-dist", cfg.WebDistDir, "Optional path to frontend dist directory (auto-discovered if empty)")
	fs.DurationVar(&cfg.PollInterval, "poll-interval", cfg.PollInterval, "Mihomo /connections poll interval")
	fs.DurationVar(&cfg.ProxyInterval, "proxy-interval", cfg.ProxyInterval, "Mihomo /proxies health snapshot interval")
	fs.DurationVar(&cfg.AgyPollInterval, "agy-interval", cfg.AgyPollInterval, "External CLI log tail interval")
	fs.IntVar(&cfg.AgyInitialFiles, "agy-files", cfg.AgyInitialFiles, "Number of most recent log files to tail")
	fs.Int64Var(&cfg.AgyMaxBackfillKB, "agy-backfill-kb", cfg.AgyMaxBackfillKB, "Max KB parsed per file on initial backfill (0 = unlimited); earlier bytes are scanned to count lines")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	explicit := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		explicit[f.Name] = true
	})
	if explicit["portable"] && cfg.Portable && os.Getenv("STARLINE_DATA_DIR") == "" {
		cfg.DataDir = defaultDataDirForMode(true)
		if os.Getenv("STARLINE_RUN_DIR") == "" {
			cfg.RunDir = DefaultRunDir(cfg.DataDir)
		}
		if !explicit["token-file"] && os.Getenv("STARLINE_TOKEN_FILE") == "" {
			cfg.TokenFile = DefaultTokenFile(cfg.RunDir)
		}
		if !explicit["db"] && os.Getenv("STARLINE_DB") == "" {
			cfg.DBPath = filepath.Join(cfg.DataDir, "starline.db")
		}
		if !explicit["log-dir"] && os.Getenv("STARLINE_LOG_DIR") == "" {
			cfg.LogDir = defaultLogDir(cfg.DBPath)
		}
	}
	if err := ResolvePathsAndSecrets(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// DiscoverWebDist checks common locations for web/dist without failing if missing.
func DiscoverWebDist() string {
	candidates := []string{
		filepath.Join("web", "dist"),
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "web", "dist"),
			filepath.Join(exeDir, "dist"),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(filepath.Join(c, "index.html")); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func discoverFileUp(rel string) string {
	starts := make([]string, 0, 2)
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	for _, start := range starts {
		dir := start
		for i := 0; i < 4; i++ {
			candidate := filepath.Join(dir, rel)
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				return candidate
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return ""
}

// ReadClashSecret extracts only the top-level `secret:` scalar from clash-verge.yaml.
// It never returns any other fields from the YAML file.
func ReadClashSecret(path string) (string, error) {
	data, err := yamlguard.ReadFileLimited(path, yamlguard.DefaultMaxBytes)
	if err != nil {
		return "", err
	}
	var doc struct {
		Secret string `yaml:"secret"`
	}
	if err := yamlguard.UnmarshalSafe(data, &doc, yamlguard.Options{}); err != nil {
		return "", err
	}
	return strings.TrimSpace(doc.Secret), nil
}
