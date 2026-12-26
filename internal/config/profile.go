package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"starline/internal/yamlguard"
)

// CurrentProfileSchemaVersion is the highest starline.profile.yaml schema version
// supported by this binary.
const CurrentProfileSchemaVersion = 1

// Profile holds optional declarative personal/environment routing, classification,
// isolation, log tailing, and UI preferences. It must NEVER contain secrets
// (UUIDs, passwords, subscription URLs, tokens, or private relay IPs).
type Profile struct {
	SchemaVersion  int                `yaml:"schema_version,omitempty" json:"schema_version,omitempty"`
	Name           string             `yaml:"name" json:"name"`
	Mihomo         ProfileMihomo      `yaml:"mihomo" json:"mihomo"`
	Config         ProfileConfig      `yaml:"config" json:"config"`
	Classification ProfileClassify    `yaml:"classification" json:"classification"`
	LongConnWatch  ProfileLongConn    `yaml:"long_conn_watch" json:"long_conn_watch"`
	Detection      *DetectionConfig   `yaml:"detection,omitempty" json:"detection,omitempty"`
	Isolation      []IsolationRule    `yaml:"isolation" json:"isolation"`
	LogTailers     []ProfileLogTailer `yaml:"log_tailers" json:"log_tailers"`
	UI             ProfileUI          `yaml:"ui" json:"ui"`
}

// ProfileMihomo configures local Mihomo controller and binary paths.
type ProfileMihomo struct {
	ControllerURL string `yaml:"controller_url" json:"controller_url"`
	ProxyURL      string `yaml:"proxy_url" json:"proxy_url"`
	SecretFile    string `yaml:"secret_file" json:"secret_file"`
	ProfilesDir   string `yaml:"profiles_dir" json:"profiles_dir"`
	MihomoExePath string `yaml:"mihomo_exe_path" json:"mihomo_exe_path"`
}

// ProfileConfig configures optional local config YAML and validation/deploy scripts.
type ProfileConfig struct {
	RepoConfigPath string `yaml:"repo_config_path" json:"repo_config_path"`
	ValidateScript string `yaml:"validate_script" json:"validate_script"`
	DeployScript   string `yaml:"deploy_script" json:"deploy_script"`
}

// ProfileClassify provides explicit overrides for structural proxy group classification,
// relay dst-IP redaction keywords, and UI noise filters.
type ProfileClassify struct {
	PriorityGroups []string `yaml:"priority_groups" json:"priority_groups"`
	InfraGroups    []string `yaml:"infra_groups" json:"infra_groups"`
	PoolGroups     []string `yaml:"pool_groups" json:"pool_groups"`
	RelayKeywords  []string `yaml:"relay_keywords" json:"relay_keywords"`
	NoiseGroups    []string `yaml:"noise_groups" json:"noise_groups"`
	NoiseHosts     []string `yaml:"noise_hosts" json:"noise_hosts"`
}

// ProfileLongConn defines long-lived connection watch criteria for cliff-drop detection.
type ProfileLongConn struct {
	Hosts         []string `yaml:"hosts" json:"hosts"`
	HostKeywords  []string `yaml:"host_keywords" json:"host_keywords"`
	GroupKeywords []string `yaml:"group_keywords" json:"group_keywords"`
}

// IsolationRule declaratively enforces single-exit or provider isolation on policy groups.
type IsolationRule struct {
	ID                 string   `yaml:"id" json:"id"`
	Name               string   `yaml:"name" json:"name"`
	Groups             []string `yaml:"groups" json:"groups"`
	AllowedProxies     []string `yaml:"allowed_proxies" json:"allowed_proxies"`
	ForbiddenProviders []string `yaml:"forbidden_providers" json:"forbidden_providers"`
}

// ProfileLogTailer configures an optional read-only external log tailer.
type ProfileLogTailer struct {
	Name        string   `yaml:"name" json:"name"`
	Kind        string   `yaml:"kind" json:"kind"`
	Dir         string   `yaml:"dir" json:"dir"`
	Glob        string   `yaml:"glob" json:"glob"`
	SkipHosts   []string `yaml:"skip_hosts" json:"skip_hosts"`
	DefaultHost string   `yaml:"default_host,omitempty" json:"default_host,omitempty"`
}

// ProfileUI defines optional UI defaults without hardcoding personal values in code.
type ProfileUI struct {
	DefaultGroup    string   `yaml:"default_group" json:"default_group"`
	ProbeTargets    []string `yaml:"probe_targets" json:"probe_targets"`
	HostFilterChips []string `yaml:"host_filter_chips" json:"host_filter_chips"`
	ZashboardURL    string   `yaml:"zashboard_url" json:"zashboard_url"`
}

var reWinEnv = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_]*)%`)

// DefaultProfileFileName is the optional auto-discovered profile filename.
const DefaultProfileFileName = "starline.profile.yaml"

// DiscoverProfilePath checks STARLINE_PROFILE, then cwd/starline.profile.yaml,
// then exeDir/starline.profile.yaml. It never walks parent directories so running
// from an isolated empty directory stays strictly zero-profile.
func DiscoverProfilePath() string {
	if env := strings.TrimSpace(os.Getenv("STARLINE_PROFILE")); env != "" {
		return env
	}
	candidates := make([]string, 0, 2)
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		candidates = append(candidates, filepath.Join(cwd, DefaultProfileFileName))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), DefaultProfileFileName))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// LoadProfile reads and parses a declarative starline.profile.yaml file, expanding
// environment variables (%VAR% / ${VAR}), leading ~, and relative file paths
// against the profile's directory.
func LoadProfile(path string) (Profile, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return Profile{}, nil
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return Profile{}, fmt.Errorf("resolve profile path %s: %w", path, err)
	}
	data, err := yamlguard.ReadFileLimited(absPath, 1<<20)
	if err != nil {
		return Profile{}, fmt.Errorf("read profile %s: %w", absPath, err)
	}
	var p Profile
	if err := yamlguard.UnmarshalSafe(data, &p, yamlguard.Options{MaxBytes: 1 << 20}); err != nil {
		return Profile{}, fmt.Errorf("parse profile %s: %w", absPath, err)
	}
	if p.SchemaVersion < 0 || p.SchemaVersion > CurrentProfileSchemaVersion {
		return Profile{}, fmt.Errorf("unsupported profile schema_version %d (max supported: %d)", p.SchemaVersion, CurrentProfileSchemaVersion)
	}

	baseDir := filepath.Dir(absPath)
	p.Mihomo.ControllerURL = strings.TrimRight(strings.TrimSpace(p.Mihomo.ControllerURL), "/")
	p.Mihomo.ProxyURL = strings.TrimRight(strings.TrimSpace(p.Mihomo.ProxyURL), "/")
	p.Mihomo.SecretFile = expandProfilePath(baseDir, p.Mihomo.SecretFile)
	p.Mihomo.ProfilesDir = expandProfilePath(baseDir, p.Mihomo.ProfilesDir)
	p.Mihomo.MihomoExePath = expandProfilePath(baseDir, p.Mihomo.MihomoExePath)

	p.Config.RepoConfigPath = expandProfilePath(baseDir, p.Config.RepoConfigPath)
	p.Config.ValidateScript = expandProfilePath(baseDir, p.Config.ValidateScript)
	p.Config.DeployScript = expandProfilePath(baseDir, p.Config.DeployScript)

	for i := range p.LogTailers {
		p.LogTailers[i].Dir = expandProfilePath(baseDir, p.LogTailers[i].Dir)
		p.LogTailers[i].Glob = strings.TrimSpace(p.LogTailers[i].Glob)
		if p.LogTailers[i].Glob == "" {
			p.LogTailers[i].Glob = "cli-*.log"
		}
		if p.LogTailers[i].Kind == "" {
			p.LogTailers[i].Kind = "agy_cli"
		}
	}

	p.UI.DefaultGroup = strings.TrimSpace(p.UI.DefaultGroup)
	p.UI.ZashboardURL = strings.TrimSpace(p.UI.ZashboardURL)

	return p, nil
}

func expandProfilePath(baseDir, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reWinEnv.ReplaceAllStringFunc(s, func(match string) string {
		key := strings.Trim(match, "%")
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		return match
	})
	s = os.ExpandEnv(s)
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			rest := strings.TrimLeft(s[1:], `/\`)
			s = filepath.Join(home, rest)
		}
	}
	if !filepath.IsAbs(s) && baseDir != "" {
		s = filepath.Join(baseDir, s)
	}
	return filepath.Clean(s)
}
