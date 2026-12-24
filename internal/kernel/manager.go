package kernel

import (
	"context"
	"errors"

	"starline/internal/mihomo"
	"starline/internal/redact"
)

// ErrUnsupported is returned when an adapter does not support a lifecycle or TUN operation.
var ErrUnsupported = errors.New("operation not supported by external mihomo adapter")

// Capabilities describes what kernel-level actions a Manager implementation supports.
type Capabilities struct {
	ManageLifecycle bool `json:"manage_lifecycle"`
	ManageTUN       bool `json:"manage_tun"`
	ReloadConfig    bool `json:"reload_config"`
}

// Status reports the current connectivity and metadata of the Mihomo kernel.
type Status struct {
	Mode      string `json:"mode"`
	Connected bool   `json:"connected"`
	Version   string `json:"version,omitempty"`
	Meta      bool   `json:"meta,omitempty"`
	URL       string `json:"url"`
	Error     string `json:"error,omitempty"`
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

func (a *ExternalMihomoAdapter) Capabilities() Capabilities {
	return Capabilities{
		ManageLifecycle: false,
		ManageTUN:       false,
		ReloadConfig:    false,
	}
}

func (a *ExternalMihomoAdapter) Status(ctx context.Context) (Status, error) {
	st := Status{
		Mode: "external",
		URL:  a.baseURL,
	}
	if a.client == nil {
		st.Error = "mihomo client is nil"
		return st, errors.New(st.Error)
	}
	v, err := a.client.Version(ctx)
	if err != nil {
		st.Error = redact.Text(err.Error())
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
