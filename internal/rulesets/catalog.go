package rulesets

import "strings"

const (
	// MirrorJSDelivr is the default CDN mirror for MetaCubeX meta-rules-dat assets.
	MirrorJSDelivr = "jsdelivr"
	// MirrorGitHub fetches MetaCubeX meta-rules-dat assets directly from GitHub Raw.
	MirrorGitHub = "github"

	jsdelivrBaseURL = "https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/"
	githubBaseURL   = "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/meta/geo/"

	defaultProviderInterval = 86400
)

// Canonical Starline managed business proxy group names.
const (
	GroupProxy     = "🚀 节点选择"
	GroupAuto      = "⚡ 自动选择"
	GroupNonHKAuto = "🌏 非港高速"
	GroupAI        = "✨ AI 服务"
	GroupDev       = "💻 开发与代码"
	GroupStreaming = "🎬 流媒体"
	GroupIM        = "💬 即时通讯"
	GroupAds       = "🛡️ 广告拦截"
	GroupDirect    = "🎯 全球直连"
	GroupFallback  = "🐟 漏网之鱼"
)

// ProviderSpec describes a single managed MetaCubeX .mrs rule-provider entry.
type ProviderSpec struct {
	ID       string `json:"id"`       // e.g. "sl-ai"
	Module   string `json:"module"`   // "core" | "ai" | "dev" | "streaming" | "im" | "ads_block" | "china_direct"
	Behavior string `json:"behavior"` // "domain" | "ipcidr"
	Format   string `json:"format"`   // "mrs"
	GeoPath  string `json:"geo_path"` // e.g. "geosite/category-ai-!cn.mrs"
	Path     string `json:"path"`     // relative path "./ruleset/sl-ai.mrs"
	Interval int    `json:"interval"` // 86400
}

// ModuleSpec describes a toggleable module in the Starline managed rule template.
type ModuleSpec struct {
	ID                string   `json:"id"` // "ai" | "dev" | "streaming" | "im" | "ads_block" | "china_direct"
	TargetGroup       string   `json:"target_group"`
	Providers         []string `json:"providers"`
	BuiltinPatchCount int      `json:"builtin_patch_count"`
	DefaultEnabled    bool     `json:"default_enabled"`
}

var catalogProviders = []ProviderSpec{
	{
		ID:       "sl-private-domain",
		Module:   "core",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/private.mrs",
		Path:     "./ruleset/sl-private-domain.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-private-ip",
		Module:   "core",
		Behavior: "ipcidr",
		Format:   "mrs",
		GeoPath:  "geoip/private.mrs",
		Path:     "./ruleset/sl-private-ip.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-ads",
		Module:   "ads_block",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/category-ads-all.mrs",
		Path:     "./ruleset/sl-ads.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-ai",
		Module:   "ai",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/category-ai-!cn.mrs",
		Path:     "./ruleset/sl-ai.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-github",
		Module:   "dev",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/github.mrs",
		Path:     "./ruleset/sl-github.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-dev",
		Module:   "dev",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/category-dev.mrs",
		Path:     "./ruleset/sl-dev.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-youtube",
		Module:   "streaming",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/youtube.mrs",
		Path:     "./ruleset/sl-youtube.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-netflix",
		Module:   "streaming",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/netflix.mrs",
		Path:     "./ruleset/sl-netflix.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-disney",
		Module:   "streaming",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/disney.mrs",
		Path:     "./ruleset/sl-disney.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-spotify",
		Module:   "streaming",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/spotify.mrs",
		Path:     "./ruleset/sl-spotify.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-telegram-domain",
		Module:   "im",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/telegram.mrs",
		Path:     "./ruleset/sl-telegram-domain.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-telegram-ip",
		Module:   "im",
		Behavior: "ipcidr",
		Format:   "mrs",
		GeoPath:  "geoip/telegram.mrs",
		Path:     "./ruleset/sl-telegram-ip.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-cn-domain",
		Module:   "china_direct",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/cn.mrs",
		Path:     "./ruleset/sl-cn-domain.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-cn-ip",
		Module:   "china_direct",
		Behavior: "ipcidr",
		Format:   "mrs",
		GeoPath:  "geoip/cn.mrs",
		Path:     "./ruleset/sl-cn-ip.mrs",
		Interval: defaultProviderInterval,
	},
	{
		ID:       "sl-gfw",
		Module:   "core",
		Behavior: "domain",
		Format:   "mrs",
		GeoPath:  "geosite/geolocation-!cn.mrs",
		Path:     "./ruleset/sl-gfw.mrs",
		Interval: defaultProviderInterval,
	},
}

var aiPatchDomains = []string{
	"generativelanguage.googleapis.com",
	"cloudcode-pa.googleapis.com",
	"daily-cloudcode-pa.googleapis.com",
	"aistudio.google.com",
	"gemini.google.com",
	"deepmind.google",
	"anthropic.com",
	"claude.ai",
	"claude.com",
	"openai.com",
	"chatgpt.com",
	"ab.chatgpt.com",
	"ios.chat.openai.com",
	"api.openai.com",
	"oaistatic.com",
	"oaiusercontent.com",
	"cursor.sh",
	"cursor.com",
	"windsurf.com",
	"codeium.com",
	"openrouter.ai",
	"perplexity.ai",
	"x.ai",
	"groq.com",
	"together.ai",
	"mistral.ai",
	"poe.com",
}

var devPatchDomains = []string{
	"colab.research.google.com",
	"colab.google",
	"huggingface.co",
	"hf.co",
	"xethub.hf.co",
	"githubcopilot.com",
	"copilot.github.com",
}

var catalogModules = []ModuleSpec{
	{
		ID:                "ai",
		TargetGroup:       GroupAI,
		Providers:         []string{"sl-ai"},
		BuiltinPatchCount: len(aiPatchDomains),
		DefaultEnabled:    true,
	},
	{
		ID:                "dev",
		TargetGroup:       GroupDev,
		Providers:         []string{"sl-github", "sl-dev"},
		BuiltinPatchCount: len(devPatchDomains),
		DefaultEnabled:    true,
	},
	{
		ID:                "streaming",
		TargetGroup:       GroupStreaming,
		Providers:         []string{"sl-youtube", "sl-netflix", "sl-disney", "sl-spotify"},
		BuiltinPatchCount: 0,
		DefaultEnabled:    true,
	},
	{
		ID:                "im",
		TargetGroup:       GroupIM,
		Providers:         []string{"sl-telegram-domain", "sl-telegram-ip"},
		BuiltinPatchCount: 0,
		DefaultEnabled:    true,
	},
	{
		ID:                "ads_block",
		TargetGroup:       GroupAds,
		Providers:         []string{"sl-ads"},
		BuiltinPatchCount: 0,
		DefaultEnabled:    true,
	},
	{
		ID:                "china_direct",
		TargetGroup:       GroupDirect,
		Providers:         []string{"sl-cn-domain", "sl-cn-ip"},
		BuiltinPatchCount: 0,
		DefaultEnabled:    true,
	},
}

var coreProviderIDs = []string{
	"sl-private-domain",
	"sl-private-ip",
	"sl-cn-domain",
	"sl-cn-ip",
	"sl-gfw",
}

var (
	managedProviderIDs   = buildProviderIDSet()
	managedPatchDomainID = buildPatchDomainSet()
)

func buildProviderIDSet() map[string]struct{} {
	set := make(map[string]struct{}, len(catalogProviders))
	for _, p := range catalogProviders {
		set[p.ID] = struct{}{}
	}
	return set
}

func buildPatchDomainSet() map[string]struct{} {
	set := make(map[string]struct{}, len(aiPatchDomains)+len(devPatchDomains))
	for _, d := range aiPatchDomains {
		set[strings.ToLower(strings.TrimSpace(d))] = struct{}{}
	}
	for _, d := range devPatchDomains {
		set[strings.ToLower(strings.TrimSpace(d))] = struct{}{}
	}
	return set
}

// NormalizeMirror canonicalizes a rule-provider mirror identifier.
// Defaults to MirrorJSDelivr for empty or unrecognized inputs.
func NormalizeMirror(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case MirrorGitHub:
		return MirrorGitHub
	default:
		return MirrorJSDelivr
	}
}

// AlternateMirror returns the fallback mirror paired with mirror (jsdelivr <-> github).
func AlternateMirror(mirror string) string {
	if NormalizeMirror(mirror) == MirrorGitHub {
		return MirrorJSDelivr
	}
	return MirrorGitHub
}

// MetaRulesURL constructs the upstream URL for a MetaCubeX meta-rules-dat geo asset.
func MetaRulesURL(mirror, relPath string) string {
	rel := strings.TrimPrefix(strings.TrimSpace(relPath), "/")
	if NormalizeMirror(mirror) == MirrorGitHub {
		return githubBaseURL + rel
	}
	return jsdelivrBaseURL + rel
}

// MetaRulesFallbackURL constructs the alternate mirror URL for a MetaCubeX meta-rules-dat geo asset.
func MetaRulesFallbackURL(mirror, relPath string) string {
	return MetaRulesURL(AlternateMirror(mirror), relPath)
}

// CoreProviderIDs returns a copy of the critical core rule-provider IDs used for
// offline pre-seeding and UI fallback.
func CoreProviderIDs() []string {
	out := make([]string, len(coreProviderIDs))
	copy(out, coreProviderIDs)
	return out
}

// Providers returns a copy of all managed rule-provider specifications.
func Providers() []ProviderSpec {
	out := make([]ProviderSpec, len(catalogProviders))
	copy(out, catalogProviders)
	return out
}

// Modules returns a copy of all configurable managed rule modules.
func Modules() []ModuleSpec {
	out := make([]ModuleSpec, len(catalogModules))
	for i, m := range catalogModules {
		cp := m
		cp.Providers = make([]string, len(m.Providers))
		copy(cp.Providers, m.Providers)
		out[i] = cp
	}
	return out
}

// AIPatchDomains returns a copy of embedded AI long-connection patch domains.
func AIPatchDomains() []string {
	out := make([]string, len(aiPatchDomains))
	copy(out, aiPatchDomains)
	return out
}

// DevPatchDomains returns a copy of embedded developer patch domains.
func DevPatchDomains() []string {
	out := make([]string, len(devPatchDomains))
	copy(out, devPatchDomains)
	return out
}

// IsManagedProviderID reports whether id belongs to the managed Starline catalog.
func IsManagedProviderID(id string) bool {
	_, ok := managedProviderIDs[strings.TrimSpace(id)]
	return ok
}

// IsManagedPatchDomain reports whether domain is in the built-in AI or Dev patch lists.
func IsManagedPatchDomain(domain string) bool {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	_, ok := managedPatchDomainID[d]
	return ok
}
