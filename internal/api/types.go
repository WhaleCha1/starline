package api

import (
	"starline/internal/assets"
	"starline/internal/cfgcheck"
	"starline/internal/collector"
	"starline/internal/compiler"
	"starline/internal/config"
	"starline/internal/kernel"
	"starline/internal/nodes"
	"starline/internal/probe"
	"starline/internal/rules"
	"starline/internal/sysproxy"
)

type HealthResponse struct {
	ProbeRunning            bool   `json:"probe_running"`
	OK                      bool   `json:"ok"`
	MihomoConnected         bool   `json:"mihomo_connected"`
	DBPath                  string `json:"db_path"`
	UptimeS                 int64  `json:"uptime_s"`
	SampleCount             int64  `json:"sample_count"`
	Version                 string `json:"version"`
	CurrentUpBps            int64  `json:"current_up_bps"`
	CurrentDownBps          int64  `json:"current_down_bps"`
	CollectorDroppedBatches int64  `json:"collector_dropped_batches"`
	CollectorDroppedRows    int64  `json:"collector_dropped_rows"`
	LogDroppedCount         uint64 `json:"log_dropped_count"`
	EventBusDropped         uint64 `json:"event_bus_dropped"`
}

type ChainSummary struct {
	Group string   `json:"group"`
	Chain []string `json:"chain"`
}

type OnboardingStatus struct {
	MihomoConnected bool   `json:"mihomo_connected"`
	ProfileLoaded   bool   `json:"profile_loaded"`
	HasSessions     bool   `json:"has_sessions"`
	HasProbes       bool   `json:"has_probes"`
	ControllerURL   string `json:"controller_url"`
	MixedProxyURL   string `json:"mixed_proxy_url"`
}

type FastestBusinessGroup struct {
	Name    string `json:"name"`
	Now     string `json:"now"`
	DelayMS int    `json:"delay_ms"`
	Alive   bool   `json:"alive"`
}

type OverviewResponse struct {
	ActiveCount                int                   `json:"active_count"`
	ClosedCount                int64                 `json:"closed_count"`
	CliffDropCount             int64                 `json:"cliff_drop_count"`
	AnomalyDropCount           int64                 `json:"anomaly_drop_count"`
	IdleRecycleCount           int64                 `json:"idle_recycle_count"`
	SuspectedTimeoutCount      int64                 `json:"suspected_timeout_count"`
	AgyRetryCount              int64                 `json:"agy_retry_count"`
	LongestAIDurationMS        int64                 `json:"longest_ai_duration_ms"`
	CurrentChains              []ChainSummary        `json:"current_chains"`
	Window                     string                `json:"window"`
	TodayUpBytes               int64                 `json:"today_up_bytes"`
	TodayDownBytes             int64                 `json:"today_down_bytes"`
	TodayTransportUpBytes      int64                 `json:"today_transport_up_bytes"`
	TodayTransportDownBytes    int64                 `json:"today_transport_down_bytes"`
	KernelUpBytes              *int64                `json:"kernel_up_bytes"`
	KernelDownBytes            *int64                `json:"kernel_down_bytes"`
	KernelCountersObservedAt   *string               `json:"kernel_counters_observed_at"`
	KernelEpochObservedAt      *string               `json:"kernel_epoch_observed_at"`
	TodayClosedCount           int64                 `json:"today_closed_count"`
	TodayCliffDropCount        int64                 `json:"today_cliff_drop_count"`
	TodayAnomalyDropCount      int64                 `json:"today_anomaly_drop_count"`
	TodayIdleRecycleCount      int64                 `json:"today_idle_recycle_count"`
	TodaySuspectedTimeoutCount int64                 `json:"today_suspected_timeout_count"`
	CurrentUpBps               int64                 `json:"current_up_bps"`
	CurrentDownBps             int64                 `json:"current_down_bps"`
	Onboarding                 OnboardingStatus      `json:"onboarding"`
	QuickHealth                string                `json:"quick_health"`
	FastestBusinessGroup       *FastestBusinessGroup `json:"fastest_business_group,omitempty"`
}

type ProfileDiscoverResponse struct {
	ProfileLoaded              bool     `json:"profile_loaded"`
	ExampleAvailable           bool     `json:"example_available"`
	SuggestedDefaultGroup      string   `json:"suggested_default_group"`
	DetectedBusinessGroups     []string `json:"detected_business_groups"`
	DetectedBusinessGroupCount int      `json:"detected_business_group_count"`
	DetectedGroupCount         int      `json:"detected_group_count"`
	ConfigHint                 string   `json:"config_hint"`
}

type ActiveConnectionDTO struct {
	ID          string   `json:"id"`
	Host        string   `json:"host"`
	DstIP       string   `json:"dst_ip"`
	DstPort     string   `json:"dst_port"`
	Network     string   `json:"network"`
	Process     string   `json:"process"`
	Rule        string   `json:"rule"`
	RulePayload string   `json:"rule_payload"`
	Chain       []string `json:"chain"`
	OpenTS      string   `json:"open_ts"`
	DurationMS  int64    `json:"duration_ms"`
	IdleMS      int64    `json:"idle_ms"`
	UpBytes     int64    `json:"up_bytes"`
	DownBytes   int64    `json:"down_bytes"`
	IsTransport bool     `json:"is_transport"`
}

type ActiveResponse struct {
	Connections []ActiveConnectionDTO `json:"connections"`
}

type SessionDTO struct {
	ID                int64    `json:"id"`
	ConnID            string   `json:"conn_id,omitempty"`
	Host              string   `json:"host"`
	DstIP             string   `json:"dst_ip"`
	DstPort           string   `json:"dst_port"`
	Network           string   `json:"network"`
	Process           string   `json:"process"`
	Rule              string   `json:"rule"`
	RulePayload       string   `json:"rule_payload"`
	Chain             []string `json:"chain"`
	OpenTS            string   `json:"open_ts"`
	CloseTS           string   `json:"close_ts"`
	DurationMS        int64    `json:"duration_ms"`
	LastActiveTS      string   `json:"last_active_ts"`
	IdleBeforeCloseMS int64    `json:"idle_before_close_ms"`
	UpBytes           int64    `json:"up_bytes"`
	DownBytes         int64    `json:"down_bytes"`
	IsTransport       bool     `json:"is_transport"`
	CliffBucket       string   `json:"cliff_bucket"`
	CloseReason       string   `json:"close_reason"`
	CorrelatedError   bool     `json:"correlated_error"`
	MatchedWindowS    int      `json:"matched_window_s"`
}

type SessionsResponse struct {
	Sessions              []SessionDTO `json:"sessions"`
	TotalCount            int64        `json:"total_count"`
	AnomalyDropCount      int64        `json:"anomaly_drop_count"`
	IdleRecycleCount      int64        `json:"idle_recycle_count"`
	SuspectedTimeoutCount int64        `json:"suspected_timeout_count"`
}

type HistogramBucket struct {
	Label                 string `json:"label"`
	MinS                  int    `json:"min_s"`
	MaxS                  *int   `json:"max_s"`
	Count                 int64  `json:"count"`
	CliffDanger           bool   `json:"cliff_danger"`
	BandKind              string `json:"band_kind"`
	AnomalyCount          int64  `json:"anomaly_count"`
	RecycleCount          int64  `json:"recycle_count"`
	SuspectedTimeoutCount int64  `json:"suspected_timeout_count"`
}

type HistogramResponse struct {
	Buckets []HistogramBucket `json:"buckets"`
}

type TimelineEvent struct {
	ID              string   `json:"id"`
	ConnID          string   `json:"conn_id,omitempty"`
	TS              string   `json:"ts"`
	Kind            string   `json:"kind"`
	Severity        string   `json:"severity"`
	Host            string   `json:"host"`
	Process         string   `json:"process,omitempty"`
	Title           string   `json:"title"`
	Detail          string   `json:"detail"`
	Chain           []string `json:"chain,omitempty"`
	DurationMS      *int64   `json:"duration_ms,omitempty"`
	IdleMS          *int64   `json:"idle_ms,omitempty"`
	CloseReason     string   `json:"close_reason,omitempty"`
	CorrelatedError *bool    `json:"correlated_error,omitempty"`
	MatchedWindowS  *int     `json:"matched_window_s,omitempty"`
	Rule            string   `json:"rule,omitempty"`
	RulePayload     string   `json:"rule_payload,omitempty"`
}

type TimelineResponse struct {
	Events    []TimelineEvent `json:"events"`
	Processes []string        `json:"processes,omitempty"`
}

type ReliabilityNode struct {
	Name                string  `json:"name"`
	ChainHead           string  `json:"chain_head"`
	ConnCount           int64   `json:"conn_count"`
	SurvivalSampleCount int64   `json:"survival_sample_count"`
	Over60sSurvivalPct  float64 `json:"over_60s_survival_pct"`
	LongConnSampleCount int64   `json:"long_conn_sample_count"`
	LongConnSurvivalPct float64 `json:"long_conn_survival_pct"`
	ShortConnCount      int64   `json:"short_conn_count"`
	CliffDrops          int64   `json:"cliff_drops"`
	AnomalyDrops        int64   `json:"anomaly_drops"`
	IdleRecycles        int64   `json:"idle_recycles"`
	SuspectedTimeouts   int64   `json:"suspected_timeouts"`
	AvgDelayMS          float64 `json:"avg_delay_ms"`
	P95DelayMS          float64 `json:"p95_delay_ms"`
	UpBytes             int64   `json:"up_bytes"`
	DownBytes           int64   `json:"down_bytes"`
	Alive               bool    `json:"alive"`
}

type ReliabilityResponse struct {
	Nodes []ReliabilityNode `json:"nodes"`
}

type ProxyHistoryPoint struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
}

type ProxyChainHopDTO struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Kind        string `json:"kind"` // "group" | "relay_exit" | "leaf" | "builtin"
	DelayMS     int    `json:"delay_ms"`
	Alive       bool   `json:"alive"`
	DialerProxy string `json:"dialer_proxy,omitempty"`
	Switchable  bool   `json:"switchable"`
	CleanName   string `json:"clean_name,omitempty"`
	ProviderTag string `json:"provider_tag,omitempty"`
	RegionCode  string `json:"region_code,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Multiplier  string `json:"multiplier,omitempty"`
	IsInfoNode  bool   `json:"is_info_node,omitempty"`
}

type ProxyMemberMetaDTO struct {
	Type        string `json:"type"`
	DelayMS     int    `json:"delay_ms"`
	Alive       bool   `json:"alive"`
	IsGroup     bool   `json:"is_group"`
	DialerProxy string `json:"dialer_proxy,omitempty"`
	CleanName   string `json:"clean_name,omitempty"`
	ProviderTag string `json:"provider_tag,omitempty"`
	RegionCode  string `json:"region_code,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Multiplier  string `json:"multiplier,omitempty"`
	IsInfoNode  bool   `json:"is_info_node,omitempty"`
}

type ProxyGroupDTO struct {
	Scenario         string                         `json:"scenario,omitempty"`
	ScenarioReady    bool                           `json:"scenario_ready,omitempty"`
	Name             string                         `json:"name"`
	Type             string                         `json:"type"`
	Tier             string                         `json:"tier,omitempty"`
	Now              string                         `json:"now"`
	All              []string                       `json:"all"`
	Alive            bool                           `json:"alive"`
	DelayMS          int                            `json:"delay_ms"`
	DelayHealth      string                         `json:"delay_health,omitempty"`
	History          []ProxyHistoryPoint            `json:"history"`
	DialerProxy      string                         `json:"dialer_proxy,omitempty"`
	Fixed            string                         `json:"fixed,omitempty"`
	Hidden           bool                           `json:"hidden,omitempty"`
	ProviderName     string                         `json:"provider_name,omitempty"`
	TestURL          string                         `json:"test_url,omitempty"`
	ConfiguredFirst  string                         `json:"configured_first,omitempty"`
	CacheDiverged    bool                           `json:"cache_diverged,omitempty"`
	StoreSelected    bool                           `json:"store_selected,omitempty"`
	AttentionReasons []string                       `json:"attention_reasons,omitempty"`
	ResolvedChain    []ProxyChainHopDTO             `json:"resolved_chain,omitempty"`
	IsChained        bool                           `json:"is_chained"`
	HasDialerChain   bool                           `json:"has_dialer_chain"`
	MemberMeta       map[string]*ProxyMemberMetaDTO `json:"member_meta,omitempty"`
}

type ProxiesResponse struct {
	Groups []ProxyGroupDTO `json:"groups"`
}

type ProbeRequest struct {
	WaitSeconds int    `json:"wait_seconds"`
	TargetHost  string `json:"target_host"`
}

type ProbeCreateResponse struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

type ProbeDTO struct {
	ID          int64         `json:"id"`
	StartedAt   string        `json:"started_at"`
	FinishedAt  string        `json:"finished_at"`
	WaitSeconds int           `json:"wait_seconds"`
	TargetHost  string        `json:"target_host"`
	ProxyChain  string        `json:"proxy_chain"`
	Status      string        `json:"status"`
	ElapsedS    float64       `json:"elapsed_s"`
	Detail      string        `json:"detail"`
	Phases      *probe.Phases `json:"phases,omitempty"`
}

type ProbesResponse struct {
	Probes []ProbeDTO `json:"probes"`
}

/* --------------------------------------------------------------------------
   Phase 1 Control-Plane & Observability DTOs
   -------------------------------------------------------------------------- */

type SessionResponse struct {
	CSRFToken string `json:"csrf_token"`
}

type HopNode struct {
	Name        string    `json:"name"`
	Type        string    `json:"type"`
	Alive       bool      `json:"alive,omitempty"`
	DelayMS     int       `json:"delay_ms,omitempty"`
	DialerProxy string    `json:"dialer_proxy,omitempty"`
	Children    []HopNode `json:"children,omitempty"`
}

type SemanticHop struct {
	Role           string `json:"role"` // "egress" | "relay" | "direct" | "group"
	Label          string `json:"label"`
	Name           string `json:"name"`
	Type           string `json:"type"`
	Alive          bool   `json:"alive"`
	DelayMS        int    `json:"delay_ms"`
	DelayHealth    string `json:"delay_health"`
	DelayInherited bool   `json:"delay_inherited,omitempty"`
}

type RoutingTopDomain struct {
	Host            string `json:"host"`
	ActiveCount     int    `json:"active_count"`
	ClosedCount     int64  `json:"closed_count"`
	CliffDrops      int64  `json:"cliff_drops"`
	LastRule        string `json:"last_rule,omitempty"`
	LastRulePayload string `json:"last_rule_payload,omitempty"`
}

type RoutingRuleMatch struct {
	Index      *int   `json:"index,omitempty"`
	Type       string `json:"type"`
	Payload    string `json:"payload"`
	Proxy      string `json:"proxy"`
	Exact      bool   `json:"exact"`
	Confidence string `json:"confidence,omitempty"`
}

type RoutingGroupInfo struct {
	Name            string `json:"name"`
	Type            string `json:"type"`
	Tier            string `json:"tier"`
	Now             string `json:"now"`
	Fixed           string `json:"fixed"`
	ConfiguredFirst string `json:"configured_first,omitempty"`
	CacheDiverged   bool   `json:"cache_diverged"`
	StoreSelected   bool   `json:"store_selected"`
	DelayMS         int    `json:"delay_ms"`
	DelayHealth     string `json:"delay_health"`
	Alive           bool   `json:"alive"`
}

type RoutingCandidate struct {
	Name                string        `json:"name"`
	Type                string        `json:"type"`
	IsActive            bool          `json:"is_active"`
	Alive               bool          `json:"alive"`
	DelayMS             int           `json:"delay_ms"`
	DelayHealth         string        `json:"delay_health"`
	Over60sSurvivalPct  float64       `json:"over_60s_survival_pct"`
	SurvivalSampleCount int64         `json:"survival_sample_count"`
	LongConnSampleCount int64         `json:"long_conn_sample_count"`
	LongConnSurvivalPct float64       `json:"long_conn_survival_pct"`
	ShortConnCount      int64         `json:"short_conn_count"`
	CliffDrops          int64         `json:"cliff_drops"`
	HopTree             []HopNode     `json:"hop_tree,omitempty"`
	SemanticHops        []SemanticHop `json:"semantic_hops,omitempty"`
}

type RoutingKpis struct {
	CurrentDelayMS        int      `json:"current_delay_ms"`
	DelayHealth           string   `json:"delay_health"`
	MedianDelayMS         *float64 `json:"median_delay_ms"`
	DelaySampleCount      int      `json:"delay_sample_count"`
	MedianDelayDiffMS     *float64 `json:"median_delay_diff_ms"`
	AvgDelayDiffMS        *float64 `json:"avg_delay_diff_ms,omitempty"`
	ActiveCount           int      `json:"active_count"`
	MaxIdleMS             int64    `json:"max_idle_ms"`
	DropCount             int64    `json:"drop_count"`
	CliffCount            int64    `json:"cliff_count"`
	ClosedCount           int64    `json:"closed_count"`
	CliffDropCount        int64    `json:"cliff_drop_count"`
	AnomalyDropCount      int64    `json:"anomaly_drop_count"`
	IdleRecycleCount      int64    `json:"idle_recycle_count"`
	SuspectedTimeoutCount int64    `json:"suspected_timeout_count"`
}

type ScrubberMark struct {
	TS       string `json:"ts"`
	Kind     string `json:"kind"` // "conn_drop" | "proxy_switch" | "agy_retry"
	Label    string `json:"label"`
	Severity string `json:"severity,omitempty"`
}

type RoutingResponse struct {
	Rationale       string                   `json:"rationale"`
	IsolationStatus string                   `json:"isolation_status"` // "isolated" | "mixed" | "direct" | "unknown"
	RuleMatch       *RoutingRuleMatch        `json:"rule_match,omitempty"`
	TopDomains      []RoutingTopDomain       `json:"top_domains"`
	Group           *RoutingGroupInfo        `json:"group,omitempty"`
	Candidates      []RoutingCandidate       `json:"candidates"`
	Kpis            RoutingKpis              `json:"kpis"`
	Activity        collector.ActivitySeries `json:"activity"`
	ScrubberMarks   []ScrubberMark           `json:"scrubber_marks"`
}

type SwitchProxyRequest struct {
	Target     string `json:"target"`
	CloseConns bool   `json:"close_conns"`
}

type SwitchProxyResponse struct {
	Group         string `json:"group"`
	Now           string `json:"now"`
	Previous      string `json:"previous"`
	Fixed         string `json:"fixed"`
	StoreSelected bool   `json:"store_selected"`
	ClosedConns   int    `json:"closed_conns"`
	ElapsedMS     int64  `json:"elapsed_ms"`
}

type UnpinProxyResponse struct {
	Group     string `json:"group"`
	Now       string `json:"now,omitempty"`
	Fixed     string `json:"fixed"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

type DelayTestRequest struct {
	Group     string `json:"group"`
	Name      string `json:"name"`
	Preset    string `json:"preset"`
	TimeoutMS int    `json:"timeout_ms"`
}

type DelayTestItem struct {
	Name    string `json:"name"`
	DelayMS int    `json:"delay_ms"`
	Alive   bool   `json:"alive"`
	Error   string `json:"error,omitempty"`
}

type DelayTestResponse struct {
	Results   []DelayTestItem `json:"results"`
	ElapsedMS int64           `json:"elapsed_ms"`
}

type CloseConnectionPreview struct {
	ID      string   `json:"id"`
	Host    string   `json:"host"`
	Process string   `json:"process,omitempty"`
	Chain   []string `json:"chain,omitempty"`
}

type CloseConnectionsRequest struct {
	Scope   string `json:"scope"` // "all" | "host" | "group" | "process"
	Value   string `json:"value"`
	DryRun  bool   `json:"dry_run"`
	Confirm string `json:"confirm"`
}

type CloseConnectionsResponse struct {
	MatchedCount int                      `json:"matched_count"`
	ClosedCount  int                      `json:"closed_count"`
	DryRun       bool                     `json:"dry_run,omitempty"`
	Preview      []CloseConnectionPreview `json:"preview,omitempty"`
}

type RuntimeUIConfig struct {
	DefaultGroup      string   `json:"default_group"`
	ProbeTargets      []string `json:"probe_targets"`
	HostFilterChips   []string `json:"host_filter_chips"`
	ZashboardURL      string   `json:"zashboard_url"`
	NoiseGroups       []string `json:"noise_groups"`
	NoiseHosts        []string `json:"noise_hosts"`
	HasValidateScript bool     `json:"has_validate_script"`
	HasDeployScript   bool     `json:"has_deploy_script"`
	ProfileName       string   `json:"profile_name"`
	ProfileLoaded     bool     `json:"profile_loaded"`
}

type RetentionPolicyDTO struct {
	SessionsDays int `json:"sessions_days"`
	HealthDays   int `json:"health_days"`
	LogsDays     int `json:"logs_days"`
	AuditDays    int `json:"audit_days"`
}

type RuntimeConfigResponse struct {
	Mode           string              `json:"mode"`
	MixedPort      int                 `json:"mixed_port,omitempty"`
	MixedProxyURL  string              `json:"mixed_proxy_url"`
	ControllerAddr string              `json:"controller_addr,omitempty"`
	TUNEnabled     bool                `json:"tun_enabled"`
	LogLevel       string              `json:"log_level,omitempty"`
	StoreSelected  bool                `json:"store_selected"`
	DBSizeBytes    int64               `json:"db_size_bytes"`
	ProfileName    string              `json:"profile_name"`
	ProfileLoaded  bool                `json:"profile_loaded"`
	Retention      RetentionPolicyDTO  `json:"retention"`
	Capabilities   kernel.Capabilities `json:"capabilities"`
	UI             RuntimeUIConfig     `json:"ui"`
}

type QuickProbeRequest struct {
	Presets []string `json:"presets"`
}

type QuickProbeResult struct {
	Preset     string `json:"preset"`
	Label      string `json:"label"`
	URL        string `json:"url"`
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code"`
	LatencyMS  int64  `json:"latency_ms"`
	Error      string `json:"error,omitempty"`
}

type QuickProbeResponse struct {
	CheckedAt string             `json:"checked_at"`
	ProxyURL  string             `json:"proxy_url"`
	ElapsedMS int64              `json:"elapsed_ms"`
	Results   []QuickProbeResult `json:"results"`
}

type SystemCleanupDeleted struct {
	ConnSessions    int64 `json:"conn_sessions"`
	ActivityBuckets int64 `json:"activity_buckets"`
	AgyEvents       int64 `json:"agy_events"`
	ProxyHealth     int64 `json:"proxy_health"`
	SystemLogs      int64 `json:"system_logs"`
	ControlAudit    int64 `json:"control_audit"`
	IdleProbes      int64 `json:"idle_probes"`
}

type SystemCleanupResponse struct {
	OK           bool                 `json:"ok"`
	Deleted      SystemCleanupDeleted `json:"deleted"`
	TotalDeleted int64                `json:"total_deleted"`
	DBSizeBytes  int64                `json:"db_size_bytes"`
	ElapsedMS    int64                `json:"elapsed_ms"`
	AuditID      int64                `json:"audit_id,omitempty"`
}

type SetModeRequest struct {
	Mode string `json:"mode"`
}

type SetModeResponse struct {
	Mode     string `json:"mode"`
	Previous string `json:"previous,omitempty"`
}

type RuleEntry struct {
	Index           int    `json:"index"`
	Type            string `json:"type"`
	Payload         string `json:"payload"`
	Proxy           string `json:"proxy"`
	Size            int    `json:"size,omitempty"`
	HitCount        int    `json:"hit_count"`
	SourceLayer     string `json:"source_layer,omitempty"` // "global" | "profile_override" | "managed_ruleset" | "managed_patch" | "profile_base"
	NativeHitCount  *int64 `json:"native_hit_count,omitempty"`
	NativeMissCount *int64 `json:"native_miss_count,omitempty"`
	HitAt           string `json:"hit_at,omitempty"`
	MissAt          string `json:"miss_at,omitempty"`
}

type RefreshRuleProviderResponse struct {
	OK   bool   `json:"ok"`
	Name string `json:"name"`
}

type ProxyProviderInfo struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	VehicleType string `json:"vehicle_type,omitempty"`
	ProxyCount  int    `json:"proxy_count"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	TestURL     string `json:"test_url,omitempty"`
}

type ProxyProvidersResponse struct {
	Providers []ProxyProviderInfo `json:"providers"`
}

type RefreshProxyProviderResponse struct {
	OK   bool   `json:"ok"`
	Name string `json:"name"`
}

type FlushCacheRequest struct {
	Target string `json:"target"` // "dns" | "fakeip" | "all" (default)
}

type FlushCacheResponse struct {
	OK      bool     `json:"ok"`
	Target  string   `json:"target"`
	Flushed []string `json:"flushed"`
	Error   string   `json:"error,omitempty"`
}

type ManagedModuleInfo struct {
	ID                string   `json:"id"`
	Enabled           bool     `json:"enabled"`
	TargetGroup       string   `json:"target_group"`
	Providers         []string `json:"providers"`
	BuiltinPatchCount int      `json:"builtin_patch_count"`
}

type RuleTemplateConfig struct {
	EnableAI          bool   `json:"enable_ai"`
	EnableDev         bool   `json:"enable_dev"`
	EnableStreaming   bool   `json:"enable_streaming"`
	EnableIM          bool   `json:"enable_im"`
	EnableAdsBlock    bool   `json:"enable_ads_block"`
	EnableChinaDirect bool   `json:"enable_china_direct"`
	RulesetMirror     string `json:"ruleset_mirror"`
}

type RuleStackResponse struct {
	ActiveProfileID     string                  `json:"active_profile_id"`
	ActiveProfileName   string                  `json:"active_profile_name"`
	RuleTemplate        string                  `json:"rule_template"`
	TemplateConfig      RuleTemplateConfig      `json:"template_config"`
	ProfileShape        *nodes.ProfileShape     `json:"profile_shape,omitempty"`
	GlobalRules         []string                `json:"global_rules"`
	ProfilePrependRules []string                `json:"profile_prepend_rules"`
	ManagedModules      []ManagedModuleInfo     `json:"managed_modules"`
	DanglingGlobalRules []compiler.DanglingRule `json:"dangling_global_rules,omitempty"`
}

type RepairGlobalRulesRequest struct {
	TargetGroup string `json:"target_group,omitempty"`
	DryRun      bool   `json:"dry_run,omitempty"`
}

type RepairGlobalRulesResponse struct {
	OK             bool                    `json:"ok"`
	RepairedCount  int                     `json:"repaired_count"`
	TargetGroup    string                  `json:"target_group"`
	GlobalRules    []string                `json:"global_rules"`
	DanglingBefore []compiler.DanglingRule `json:"dangling_before"`
	Stack          *RuleStackResponse      `json:"stack,omitempty"`
	Reloaded       bool                    `json:"reloaded"`
	ReloadError    string                  `json:"reload_error,omitempty"`
	Warnings       []string                `json:"warnings,omitempty"`
	Invariants     *cfgcheck.CheckResult   `json:"invariants,omitempty"`
}

type UpdateGlobalRulesRequest struct {
	Rules []string `json:"rules"`
	Apply *bool    `json:"apply,omitempty"`
}

type UpdateGlobalRulesResponse struct {
	OK            bool                  `json:"ok"`
	Rules         []string              `json:"rules"`
	GlobalRules   []string              `json:"global_rules,omitempty"`
	Stack         *RuleStackResponse    `json:"stack,omitempty"`
	Reloaded      bool                  `json:"reloaded"`
	ReloadError   string                `json:"reload_error,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
	Invariants    *cfgcheck.CheckResult `json:"invariants,omitempty"`
	FilteredCount int                   `json:"filtered_count"`
}

type UpdateRuleTemplateRequest struct {
	ProfileID         string  `json:"profile_id,omitempty"`
	RuleTemplate      string  `json:"rule_template"`
	EnableAI          *bool   `json:"enable_ai,omitempty"`
	EnableDev         *bool   `json:"enable_dev,omitempty"`
	EnableStreaming   *bool   `json:"enable_streaming,omitempty"`
	EnableIM          *bool   `json:"enable_im,omitempty"`
	EnableAdsBlock    *bool   `json:"enable_ads_block,omitempty"`
	EnableChinaDirect *bool   `json:"enable_china_direct,omitempty"`
	RulesetMirror     *string `json:"ruleset_mirror,omitempty"`
	Apply             *bool   `json:"apply,omitempty"`
}

type UpdateRuleTemplateResponse struct {
	OK             bool                  `json:"ok"`
	ProfileID      string                `json:"profile_id"`
	RuleTemplate   string                `json:"rule_template"`
	TemplateConfig RuleTemplateConfig    `json:"template_config"`
	Stack          *RuleStackResponse    `json:"stack,omitempty"`
	Reloaded       bool                  `json:"reloaded"`
	ReloadError    string                `json:"reload_error,omitempty"`
	Warnings       []string              `json:"warnings,omitempty"`
	Invariants     *cfgcheck.CheckResult `json:"invariants,omitempty"`
	FilteredCount  int                   `json:"filtered_count"`
}

type RuleProviderInfo struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Behavior    string `json:"behavior,omitempty"`
	Format      string `json:"format,omitempty"`
	VehicleType string `json:"vehicle_type,omitempty"`
	RuleCount   int    `json:"rule_count,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	Path        string `json:"path,omitempty"`
}

type RulesResponse struct {
	Rules              []RuleEntry        `json:"rules"`
	Providers          []RuleProviderInfo `json:"providers,omitempty"`
	LiveVsRepoRuleDiff int                `json:"live_vs_repo_rule_diff"`
	RuleDiff           *rules.RuleDiff    `json:"rule_diff,omitempty"`
}

type LiveConnectionMatch struct {
	ID    string   `json:"id"`
	Host  string   `json:"host"`
	Rule  string   `json:"rule"`
	Chain []string `json:"chain"`
}

type RuleMatchResponse struct {
	Target              string               `json:"target"`
	Port                int                  `json:"port,omitempty"`
	Network             string               `json:"network,omitempty"`
	Matched             bool                 `json:"matched"`
	Exact               bool                 `json:"exact"`
	Confidence          string               `json:"confidence"` // "exact" | "ambiguous" | "none"
	Rule                *RuleEntry           `json:"rule,omitempty"`
	Chain               []string             `json:"chain,omitempty"`
	PriorSkippedRules   []rules.SkippedRule  `json:"prior_skipped_rules"`
	LiveConnectionMatch *LiveConnectionMatch `json:"live_connection_match,omitempty"`
	LiveVsRepoRuleDiff  int                  `json:"live_vs_repo_rule_diff"`
	RuleDiff            *rules.RuleDiff      `json:"rule_diff,omitempty"`
	Source              string               `json:"source,omitempty"`
	Explanation         string               `json:"explanation,omitempty"`
}

type LogEnvelopeDTO struct {
	ID      int64             `json:"id"`
	TS      string            `json:"ts"`
	Source  string            `json:"source"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	TraceID string            `json:"trace_id,omitempty"`
	ConnID  string            `json:"conn_id,omitempty"`
	Group   string            `json:"group,omitempty"`
	Fields  map[string]string `json:"fields,omitempty"`
}

type LogsResponse struct {
	Logs         []LogEnvelopeDTO `json:"logs"`
	DroppedCount uint64           `json:"dropped_count"`
	Level        string           `json:"level"`
}

type SetLogLevelRequest struct {
	Level      string `json:"level"`
	SyncMihomo bool   `json:"sync_mihomo"`
}

type SetLogLevelResponse struct {
	Level      string `json:"level"`
	SyncMihomo bool   `json:"sync_mihomo"`
}

type InvariantDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // "pass" | "warn" | "fail"
	Detail string `json:"detail"`
}

type ConfigDiffEntry struct {
	Section string `json:"section"`
	Key     string `json:"key"`
	Change  string `json:"change"` // "added" | "removed" | "modified"
	Summary string `json:"summary"`
}

type ConfigCheckResponse struct {
	MihomoSyntaxOK     bool              `json:"mihomo_syntax_ok"`
	ValidatorOK        bool              `json:"validator_ok"`
	PassCount          int               `json:"pass_count"`
	WarnCount          int               `json:"warn_count"`
	FailCount          int               `json:"fail_count"`
	Invariants         []InvariantDTO    `json:"invariants"`
	LiveVsRepoRuleDiff int               `json:"live_vs_repo_rule_diff"`
	RuleDiff           *rules.RuleDiff   `json:"rule_diff,omitempty"`
	DiffSummary        []ConfigDiffEntry `json:"diff_summary,omitempty"`
	CheckedAt          string            `json:"checked_at,omitempty"`
	CooldownS          int               `json:"cooldown_s,omitempty"`
	ErrorSummary       string            `json:"error_summary,omitempty"`
}

type ConfigPublishRequest struct {
	Confirm   string `json:"confirm"`
	SkipFetch *bool  `json:"skip_fetch"`
}

type ConfigPublishResponse struct {
	OK           bool   `json:"ok"`
	HTTPStatus   int    `json:"http_status"`
	Bytes        int    `json:"bytes"`
	RuleCount    int    `json:"rule_count"`
	AuditID      int64  `json:"audit_id,omitempty"`
	ErrorSummary string `json:"error_summary,omitempty"`
}

type DetectionSettingsResponse struct {
	Preset         string                 `json:"preset"`
	Effective      config.DetectionConfig `json:"effective"`
	Defaults       config.DetectionConfig `json:"defaults"`
	Base           config.DetectionConfig `json:"base"`
	OverriddenKeys []string               `json:"overridden_keys"`
	Source         string                 `json:"source"` // "default" | "profile" | "ui"
}

/* --------------------------------------------------------------------------
   P2-A Managed VPN Control-Plane DTOs
   -------------------------------------------------------------------------- */

// ProfileDTO is the sanitized public representation of a subscription profile.
// Raw subscription URLs, tokens, DPAPI ciphertext, and YAML bodies are NEVER returned.
type ProfileDTO struct {
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	Kind              string              `json:"kind"` // "remote" | "local" | "clash_import"
	HasURL            bool                `json:"has_url"`
	URLHost           string              `json:"url_host,omitempty"`
	HasContent        bool                `json:"has_content"`
	UserAgent         string              `json:"user_agent,omitempty"`
	UpdateIntervalMin int                 `json:"update_interval_min"`
	LastUpdatedAt     string              `json:"last_updated_at,omitempty"`
	LastError         string              `json:"last_error,omitempty"`
	UploadBytes       int64               `json:"upload_bytes"`
	DownloadBytes     int64               `json:"download_bytes"`
	TotalBytes        int64               `json:"total_bytes"`
	ExpireAt          string              `json:"expire_at,omitempty"`
	Active            bool                `json:"active"`
	Warnings          []string            `json:"warnings"`
	Shape             *nodes.ProfileShape `json:"shape,omitempty"`
	RuleTemplate      string              `json:"rule_template,omitempty"`
	CreatedAt         string              `json:"created_at,omitempty"`
	UpdatedAt         string              `json:"updated_at,omitempty"`
}

type ProfilesListResponse struct {
	Profiles []ProfileDTO `json:"profiles"`
}

type CreateProfileRequest struct {
	Name              string `json:"name"`
	Kind              string `json:"kind"` // "remote" | "local"
	URL               string `json:"url"`
	ContentYAML       string `json:"content_yaml"`
	UserAgent         string `json:"user_agent"`
	UpdateIntervalMin *int   `json:"update_interval_min,omitempty"`
	FetchNow          *bool  `json:"fetch_now"`
}

type UpdateProfileRequest struct {
	Name              *string `json:"name"`
	URL               *string `json:"url"`
	ContentYAML       *string `json:"content_yaml"`
	UserAgent         *string `json:"user_agent"`
	UpdateIntervalMin *int    `json:"update_interval_min"`
}

type ImportClashRequest struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Activate bool   `json:"activate"`
}

type ImportClashResponse struct {
	Portable              bool       `json:"portable,omitempty"`
	Profile               ProfileDTO `json:"profile"`
	ImportedCount         int        `json:"imported_count"`
	HasUnsupportedScripts bool       `json:"has_unsupported_scripts"`
	Warnings              []string   `json:"warnings"`
	Activated             bool       `json:"activated"`
	ReloadError           string     `json:"reload_error,omitempty"`
}

type ProfileActivateResponse struct {
	OK               bool                  `json:"ok"`
	ProfileID        string                `json:"profile_id"`
	ActiveConfigPath string                `json:"active_config_path,omitempty"`
	Warnings         []string              `json:"warnings"`
	Invariants       *cfgcheck.CheckResult `json:"invariants,omitempty"`
	FilteredCount    int                   `json:"filtered_count"`
	Reloaded         bool                  `json:"reloaded"`
	ReloadError      string                `json:"reload_error,omitempty"`
}

type ProfileRefreshResponse struct {
	Profile     ProfileDTO `json:"profile"`
	NotModified bool       `json:"not_modified"`
	Warnings    []string   `json:"warnings"`
	Reloaded    bool       `json:"reloaded"`
	ReloadError string     `json:"reload_error,omitempty"`
}

type ProfileOverrideDTO struct {
	ProfileID  string              `json:"profile_id"`
	Preset     string              `json:"preset"`
	Patch      compiler.TypedPatch `json:"patch"`
	CustomYAML string              `json:"custom_yaml"`
	UpdatedAt  string              `json:"updated_at,omitempty"`
	ETag       string              `json:"etag,omitempty"`
}

type CompilePreviewRequest struct {
	Preset     *string `json:"preset,omitempty"`
	PatchJSON  *string `json:"patch_json,omitempty"`
	CustomYAML *string `json:"custom_yaml,omitempty"`
}

type CompilePreviewResponse struct {
	Warnings        []string              `json:"warnings"`
	Invariants      *cfgcheck.CheckResult `json:"invariants,omitempty"`
	FilteredCount   int                   `json:"filtered_count"`
	RuleCount       int                   `json:"rule_count"`
	ProxyGroupCount int                   `json:"proxy_group_count"`
	DNSEnabled      bool                  `json:"dns_enabled"`
	SnifferEnabled  bool                  `json:"sniffer_enabled"`
	RulesPreview    []string              `json:"rules_preview"`
}

type UpdateProfileOverrideRequest struct {
	Preset     *string              `json:"preset"`
	Patch      *compiler.TypedPatch `json:"patch"`
	CustomYAML *string              `json:"custom_yaml"`
	Apply      bool                 `json:"apply"`
}

type UpdateProfileOverrideResponse struct {
	Override      ProfileOverrideDTO    `json:"override"`
	Applied       bool                  `json:"applied"`
	Warnings      []string              `json:"warnings"`
	Invariants    *cfgcheck.CheckResult `json:"invariants,omitempty"`
	FilteredCount int                   `json:"filtered_count"`
	ReloadError   string                `json:"reload_error,omitempty"`
}

type KernelStatusResponse struct {
	kernel.Status
	MixedProxyURL string              `json:"mixed_proxy_url,omitempty"`
	Capabilities  kernel.Capabilities `json:"capabilities"`
}

type KernelReloadRequest struct {
	Path string `json:"path"`
}

type KernelSwitchPortRequest struct {
	Port    int  `json:"port"`
	Confirm bool `json:"confirm"`
}

type KernelSwitchPortResponse struct {
	OK              bool   `json:"ok"`
	Port            int    `json:"port"`
	MixedProxyURL   string `json:"mixed_proxy_url"`
	SysProxyUpdated bool   `json:"sysproxy_updated"`
}

type PortInUseErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
	Port  int    `json:"port"`
}

type SysProxyStatusResponse struct {
	sysproxy.Status
	ExpectedServer string `json:"expected_server,omitempty"`
}

type SysProxyActionRequest struct {
	Action string `json:"action"` // "enable" | "disable" | "recover"
	Server string `json:"server"`
	Bypass string `json:"bypass"`
}

type SysProxyActionResponse struct {
	OK        bool   `json:"ok"`
	Action    string `json:"action"`
	Recovered *bool  `json:"recovered,omitempty"`
	sysproxy.Status
	ExpectedServer string `json:"expected_server,omitempty"`
}

type RollbackResponse struct {
	OK               bool          `json:"ok"`
	ActiveConfigPath string        `json:"active_config_path,omitempty"`
	LastGoodPath     string        `json:"last_good_path,omitempty"`
	Status           kernel.Status `json:"status"`
}

type AssetsStatusResponse struct {
	Assets []assets.AssetStatus `json:"assets"`
	Dir    string               `json:"dir,omitempty"`
}

type AssetsSyncResponse struct {
	OK     bool                 `json:"ok"`
	Assets []assets.AssetStatus `json:"assets"`
	Dir    string               `json:"dir,omitempty"`
}

/* --------------------------------------------------------------------------
   P2-B Privileged Service, TUN, Signed Kernel Upgrade & UWP Exemption DTOs
   -------------------------------------------------------------------------- */

type ServiceStatusResponse struct {
	Available          bool   `json:"available"`
	Connected          bool   `json:"connected"`
	State              string `json:"state"`
	TUNEnabled         bool   `json:"tun_enabled"`
	KernelVersion      string `json:"kernel_version,omitempty"`
	Mode               string `json:"mode"`
	InstallHint        string `json:"install_hint,omitempty"`
	SvcExeFound        bool   `json:"svc_exe_found"`
	KernelExeFound     bool   `json:"kernel_exe_found"`
	CanOneClickInstall bool   `json:"can_one_click_install"`
	InstalledSvcPath   string `json:"installed_svc_path,omitempty"`
	StagedHash         string `json:"staged_hash,omitempty"`
	InstalledHash      string `json:"installed_hash,omitempty"`
	NeedsUpgrade       bool   `json:"needs_upgrade"`
	CanUpgradeKernel   bool   `json:"can_upgrade_kernel"`
	ServiceVersion     string `json:"service_version,omitempty"`
	ProtocolVersion    int    `json:"protocol_version,omitempty"`
}

type ServiceConfirmRequest struct {
	Confirm bool `json:"confirm"`
}

type ServiceInstallResponse struct {
	OK            bool                   `json:"ok"`
	Installed     bool                   `json:"installed"`
	Connected     bool                   `json:"connected"`
	ServiceStatus *ServiceStatusResponse `json:"service_status,omitempty"`
	Message       string                 `json:"message,omitempty"`
	Error         string                 `json:"error,omitempty"`
	Code          string                 `json:"code,omitempty"`
}

type ServiceUninstallResponse struct {
	OK            bool                   `json:"ok"`
	Uninstalled   bool                   `json:"uninstalled"`
	ServiceStatus *ServiceStatusResponse `json:"service_status,omitempty"`
	Message       string                 `json:"message,omitempty"`
	Error         string                 `json:"error,omitempty"`
	Code          string                 `json:"code,omitempty"`
}

type ServiceReconnectResponse struct {
	OK            bool                   `json:"ok"`
	Connected     bool                   `json:"connected"`
	ServiceStatus *ServiceStatusResponse `json:"service_status,omitempty"`
	Message       string                 `json:"message,omitempty"`
	Error         string                 `json:"error,omitempty"`
	Code          string                 `json:"code,omitempty"`
}

type AutomationSettingsResponse struct {
	PortStrategy             string `json:"port_strategy"`
	PreferredPort            int    `json:"preferred_port"`
	AutoStartKernel          bool   `json:"auto_start_kernel"`
	AutoUpdateProfiles       bool   `json:"auto_update_profiles"`
	DefaultUpdateIntervalMin int    `json:"default_update_interval_min"`
	LaunchAtLogin            bool   `json:"launch_at_login"`
	LaunchAtLoginSupported   bool   `json:"launch_at_login_supported"`
	AutoEnableSysProxy       bool   `json:"auto_enable_sysproxy"`
	AutoEnableTUN            bool   `json:"auto_enable_tun"`
}

type UpdateAutomationSettingsRequest struct {
	PortStrategy             *string `json:"port_strategy"`
	PreferredPort            *int    `json:"preferred_port"`
	AutoStartKernel          *bool   `json:"auto_start_kernel"`
	AutoUpdateProfiles       *bool   `json:"auto_update_profiles"`
	DefaultUpdateIntervalMin *int    `json:"default_update_interval_min"`
	LaunchAtLogin            *bool   `json:"launch_at_login"`
	AutoEnableSysProxy       *bool   `json:"auto_enable_sysproxy"`
	AutoEnableTUN            *bool   `json:"auto_enable_tun"`
}

type RestorePreferredPortResponse struct {
	OK              bool   `json:"ok"`
	Port            int    `json:"port,omitempty"`
	MixedProxyURL   string `json:"mixed_proxy_url,omitempty"`
	SysProxyUpdated bool   `json:"sysproxy_updated"`
	Code            string `json:"code,omitempty"`
	Error           string `json:"error,omitempty"`
}

type TUNRequest struct {
	Enabled *bool `json:"enabled"`
}

type TUNResponse struct {
	OK         bool   `json:"ok"`
	TUNEnabled bool   `json:"tun_enabled"`
	Error      string `json:"error,omitempty"`
	Code       string `json:"code,omitempty"`
}

type KernelUpgradeRequest struct {
	Version string `json:"version"`
	Confirm bool   `json:"confirm"`
}

type KernelUpgradeResponse struct {
	OK         bool   `json:"ok"`
	Version    string `json:"version"`
	BackupPath string `json:"backup_path,omitempty"`
	Error      string `json:"error,omitempty"`
	Code       string `json:"code,omitempty"`
}

type UWPExemptRequest struct {
	PackageFamily string `json:"package_family,omitempty"`
	Enable        *bool  `json:"enable,omitempty"`
}

type UWPExemptResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Error   string `json:"error,omitempty"`
	Code    string `json:"code,omitempty"`
}
