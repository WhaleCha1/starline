package kernel

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"starline/internal/mihomo"
	"starline/internal/redact"
)

// Port selection strategies for ManagedMihomoAdapter.
const (
	PortStrategyAutoFallback = "auto_fallback"
	PortStrategyStrict       = "strict"
)

// MaxPortFallbackAttempts limits how many consecutive loopback ports are probed
// above PreferredPort when PortStrategy is PortStrategyAutoFallback.
const MaxPortFallbackAttempts = 32

// NormalizePortStrategy canonicalizes a port strategy string to either
// PortStrategyStrict or PortStrategyAutoFallback (the default).
func NormalizePortStrategy(strategy string) string {
	if strings.EqualFold(strings.TrimSpace(strategy), PortStrategyStrict) {
		return PortStrategyStrict
	}
	return PortStrategyAutoFallback
}

// Kernel lifecycle states reported in Status.State.
const (
	StateStopped  = "stopped"
	StateStarting = "starting"
	StateRunning  = "running"
	StateDegraded = "degraded"
	StateExternal = "external"
)

// ErrUnsupported is returned when an adapter does not support a lifecycle or TUN operation.
var ErrUnsupported = errors.New("operation not supported by external mihomo adapter")

// ErrPortInUse reports that a required local TCP port (such as mixed-port) is already occupied.
type ErrPortInUse struct {
	Port int
}

func (e ErrPortInUse) Error() string {
	return fmt.Sprintf("port %d is already in use", e.Port)
}

// Capabilities describes what kernel-level actions a Manager implementation supports.
type Capabilities struct {
	ManageLifecycle bool `json:"manage_lifecycle"`
	ManageTUN       bool `json:"manage_tun"`
	ReloadConfig    bool `json:"reload_config"`
}

// Status reports the current connectivity, lifecycle state, and metadata of the Mihomo kernel.
type Status struct {
	Mode             string `json:"mode"`
	State            string `json:"state"`
	Connected        bool   `json:"connected"`
	Version          string `json:"version,omitempty"`
	Meta             bool   `json:"meta,omitempty"`
	URL              string `json:"url"`
	MixedPort        int    `json:"mixed_port,omitempty"`
	PreferredPort    int    `json:"preferred_port,omitempty"`
	PortStrategy     string `json:"port_strategy,omitempty"`
	PortAutoShifted  bool   `json:"port_auto_shifted,omitempty"`
	RestartCount     int    `json:"restart_count,omitempty"`
	LastError        string `json:"last_error,omitempty"`
	ActiveConfigPath string `json:"active_config_path,omitempty"`
	LastGoodPath     string `json:"last_good_path,omitempty"`
	Error            string `json:"error,omitempty"`
}

// Manager abstracts an external (Phase 1) or managed (Phase 2) Mihomo kernel.
type Manager interface {
	Mode() string
	ProxyURL() string
	Capabilities() Capabilities
	Status(ctx context.Context) (Status, error)
	Client() *mihomo.Client
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Reload(ctx context.Context, configPath string) error
	ReloadConfig(ctx context.Context, configPath string) error
	SetTUN(ctx context.Context, enabled bool) error
	MixedPort() int
	ActiveConfigPath() string
	LastGoodPath() string
	Rollback(ctx context.Context) error
	SwitchMixedPort(ctx context.Context, port int) error
}

// ExternalMihomoAdapter wraps an externally managed Mihomo controller (e.g., Clash Verge Rev).
// All lifecycle/TUN/reload capabilities are disabled in Phase 1.
type ExternalMihomoAdapter struct {
	client   *mihomo.Client
	baseURL  string
	proxyURL string
}

// NewExternalMihomoAdapter returns a Phase 1 read/control adapter over an existing controller.
func NewExternalMihomoAdapter(client *mihomo.Client, baseURL string) *ExternalMihomoAdapter {
	return &ExternalMihomoAdapter{
		client:  client,
		baseURL: baseURL,
	}
}

// WithProxyURL sets the local HTTP proxy URL exposed by the external kernel.
func (a *ExternalMihomoAdapter) WithProxyURL(proxyURL string) *ExternalMihomoAdapter {
	a.proxyURL = proxyURL
	return a
}

func (a *ExternalMihomoAdapter) Mode() string {
	return "external"
}

func (a *ExternalMihomoAdapter) ProxyURL() string {
	return a.proxyURL
}

func (a *ExternalMihomoAdapter) MixedPort() int {
	if a.proxyURL == "" {
		return 0
	}
	u, err := url.Parse(a.proxyURL)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p < 1 || p > 65535 {
		return 0
	}
	return p
}

func (a *ExternalMihomoAdapter) ActiveConfigPath() string {
	return ""
}

func (a *ExternalMihomoAdapter) LastGoodPath() string {
	return ""
}

func (a *ExternalMihomoAdapter) Capabilities() Capabilities {
	return Capabilities{
		ManageLifecycle: false,
		ManageTUN:       false,
		ReloadConfig:    false,
	}
}

func (a *ExternalMihomoAdapter) Status(ctx context.Context) (Status, error) {
	st := Status{
		Mode:      "external",
		State:     StateExternal,
		URL:       a.baseURL,
		MixedPort: a.MixedPort(),
	}
	if a.client == nil {
		st.Error = "mihomo client is nil"
		st.LastError = st.Error
		return st, errors.New(st.Error)
	}
	v, err := a.client.Version(ctx)
	if err != nil {
		st.Error = redact.Text(err.Error())
		st.LastError = st.Error
		return st, err
	}
	st.Connected = true
	st.Version = v.Version
	st.Meta = v.Meta
	return st, nil
}

func (a *ExternalMihomoAdapter) Client() *mihomo.Client {
	return a.client
}

func (a *ExternalMihomoAdapter) Start(context.Context) error {
	return ErrUnsupported
}

func (a *ExternalMihomoAdapter) Stop(context.Context) error {
	return ErrUnsupported
}

func (a *ExternalMihomoAdapter) Reload(context.Context, string) error {
	return ErrUnsupported
}

func (a *ExternalMihomoAdapter) ReloadConfig(context.Context, string) error {
	return ErrUnsupported
}

func (a *ExternalMihomoAdapter) SetTUN(context.Context, bool) error {
	return ErrUnsupported
}

func (a *ExternalMihomoAdapter) Rollback(context.Context) error {
	return ErrUnsupported
}

func (a *ExternalMihomoAdapter) SwitchMixedPort(context.Context, int) error {
	return ErrUnsupported
}
