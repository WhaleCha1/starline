package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"starline/internal/mihomo"
)

// ServiceStatus mirrors the status payload returned by the privileged helper service.
// Secret is an ephemeral per-start credential kept strictly in memory and never logged or serialized.
type ServiceStatus struct {
	CoreAvailable   *bool    `json:"core_available,omitempty"`
	Running         bool     `json:"running"`
	State           string   `json:"state"`
	PID             int      `json:"pid,omitempty"`
	ControllerURL   string   `json:"controller_url,omitempty"`
	Secret          string   `json:"-"`
	MixedPort       int      `json:"mixed_port,omitempty"`
	TUNEnabled      bool     `json:"tun_enabled"`
	KernelVersion   string   `json:"kernel_version,omitempty"`
	Meta            bool     `json:"meta,omitempty"`
	LastError       string   `json:"last_error,omitempty"`
	ServiceVersion  string   `json:"service_version,omitempty"`
	ProtocolVersion int      `json:"protocol_version,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

// ServiceUpgradeResult mirrors the outcome of a signed kernel upgrade request.
type ServiceUpgradeResult struct {
	Version         string `json:"version"`
	PreviousVersion string `json:"previous_version,omitempty"`
	Applied         bool   `json:"applied"`
}

// ServiceUWPExemptResult mirrors the outcome of a UWP loopback exemption request.
type ServiceUWPExemptResult struct {
	PackageFamily string `json:"package_family"`
	Enabled       bool   `json:"enabled"`
	Message       string `json:"message,omitempty"`
}

// ServiceClient is the narrow IPC contract implemented via a thin adapter over svcpipc.Client.
// Keeping these types local avoids any circular dependency between internal/kernel and internal/svcpipc.
type ServiceClient interface {
	Status(ctx context.Context) (ServiceStatus, error)
	Start(ctx context.Context, configYAML []byte, mixedPort int, enableTUN *bool) (ServiceStatus, error)
	Stop(ctx context.Context) error
	Reload(ctx context.Context, configYAML []byte) (ServiceStatus, error)
	SetTUN(ctx context.Context, enabled bool) (ServiceStatus, error)
	UpgradeKernel(ctx context.Context, version string) (ServiceUpgradeResult, error)
	UWPExempt(ctx context.Context, packageFamily string, enable bool) (ServiceUWPExemptResult, error)
}

// ServiceAdapterOptions configures a ServiceMihomoAdapter.
type ServiceAdapterOptions struct {
	MixedPort        int
	ActiveConfigPath string // User-space path read locally; NEVER forwarded to the SYSTEM service.
	Logger           func(level, msg string)
	OnStateChange    func(state string)
	OnClientChange   func(client *mihomo.Client) // Optional; invoked outside locks when the controller client rotates or clears
}

// ServiceMihomoAdapter implements Manager by delegating privileged lifecycle, TUN,
// reload, upgrade, and UWP exemption operations to starline-svc over a narrow ServiceClient.
// Configuration is always read locally as YAML bytes and pushed over IPC so the SYSTEM service
// never accesses user-owned paths.
type ServiceMihomoAdapter struct {
	svc  ServiceClient
	opts ServiceAdapterOptions

	opMu sync.Mutex

	mu               sync.RWMutex
	gen              uint64
	state            string
	mixedPort        int
	preferredPort    int
	portStrategy     string
	portAutoShifted  bool
	activeConfigPath string
	lastConfigYAML   []byte
	lastGoodYAML     []byte
	baseURL          string
	secret           string // strictly in-memory; never logged or exposed in Status
	client           *mihomo.Client
	pid              int
	tunEnabled       bool
	kernelVersion    string
	meta             bool
	serviceVersion   string
	coreAvailable    bool
	coreKnown        bool
	protocolVersion  int
	capabilities     []string
	lastError        string
	warnings         []string
}

var _ Manager = (*ServiceMihomoAdapter)(nil)

// NewServiceMihomoAdapter constructs a Manager backed by the privileged helper service.
func NewServiceMihomoAdapter(client ServiceClient, opts ServiceAdapterOptions) *ServiceMihomoAdapter {
	if opts.MixedPort <= 0 {
		opts.MixedPort = DefaultMixedPort
	}
	return &ServiceMihomoAdapter{
		svc:              client,
		opts:             opts,
		state:            StateStopped,
		mixedPort:        opts.MixedPort,
		preferredPort:    opts.MixedPort,
		portStrategy:     NormalizePortStrategy(""),
		activeConfigPath: strings.TrimSpace(opts.ActiveConfigPath),
	}
}

func (a *ServiceMihomoAdapter) Mode() string {
	return "service"
}

func (a *ServiceMihomoAdapter) ProxyURL() string {
	a.mu.RLock()
	p := a.mixedPort
	a.mu.RUnlock()
	if p <= 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", p)
}

func (a *ServiceMihomoAdapter) Capabilities() Capabilities {
	return Capabilities{
		ManageLifecycle: true,
		ManageTUN:       true,
		ReloadConfig:    true,
	}
}

func (a *ServiceMihomoAdapter) MixedPort() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.mixedPort
}

func (a *ServiceMihomoAdapter) ActiveConfigPath() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.activeConfigPath
}

func (a *ServiceMihomoAdapter) LastGoodPath() string {
	return ""
}

// SetPortPolicy updates the port conflict strategy and preferred mixed-port.
// While stopped, mixedPort tracks preferredPort immediately; while running,
// portAutoShifted reflects whether the active port differs from preferredPort.
func (a *ServiceMihomoAdapter) SetPortPolicy(strategy string, preferredPort int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.portStrategy = NormalizePortStrategy(strategy)
	if preferredPort > 0 && preferredPort <= 65535 {
		a.preferredPort = preferredPort
		if a.state != StateRunning && a.state != StateStarting {
			a.mixedPort = preferredPort
			a.portAutoShifted = false
		} else {
			a.portAutoShifted = a.mixedPort != a.preferredPort
		}
	}
}

// PortPolicy returns the configured port strategy, preferred port, and whether
// the current mixed-port shifted away from preferredPort.
func (a *ServiceMihomoAdapter) PortPolicy() (strategy string, preferredPort int, autoShifted bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.portStrategy, a.preferredPort, a.portAutoShifted
}

// TUNEnabled returns the last observed TUN state reported by the service.
func (a *ServiceMihomoAdapter) TUNEnabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tunEnabled
}

// PID returns the last observed kernel process ID reported by the service.
func (a *ServiceMihomoAdapter) PID() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.pid
}

const serviceMethodUpgradeKernel = "upgrade_kernel"

// ServiceVersion returns the last observed starline-svc version string.
func (a *ServiceMihomoAdapter) ServiceVersion() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.serviceVersion
}

// ServiceCoreAvailable reports the last helper observation. Older helpers
// only prove availability while a connected kernel is running.
func (a *ServiceMihomoAdapter) ServiceCoreAvailable() (available, known bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.state == StateRunning && a.client != nil {
		return true, true
	}
	return a.coreAvailable, a.coreKnown
}

// ProtocolVersion returns the last observed starline-svc IPC protocol revision.
func (a *ServiceMihomoAdapter) ProtocolVersion() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.protocolVersion
}

// SupportsUpgradeKernel reports whether the connected starline-svc advertises
// the upgrade_kernel capability in its IPC status response.
func (a *ServiceMihomoAdapter) SupportsUpgradeKernel() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, capName := range a.capabilities {
		if capName == serviceMethodUpgradeKernel {
			return true
		}
	}
	return false
}

func (a *ServiceMihomoAdapter) Client() *mihomo.Client {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.client
}

// Status queries the helper service, refreshes the in-memory mihomo client if the
// controller endpoint or ephemeral secret changed, and returns a redacted Status snapshot.
func (a *ServiceMihomoAdapter) Status(ctx context.Context) (Status, error) {
	if a.svc == nil {
		err := errors.New("service client is nil")
		return Status{
			Mode:      "service",
			State:     StateStopped,
			MixedPort: a.MixedPort(),
			LastError: err.Error(),
			Error:     err.Error(),
		}, err
	}

	a.mu.RLock()
	reqGen := a.gen
	a.mu.RUnlock()

	svcSt, err := a.svc.Status(ctx)
	if err != nil {
		a.mu.Lock()
		if a.gen != reqGen {
			st := a.snapshotLocked()
			a.mu.Unlock()
			return st, nil
		}
		a.coreAvailable, a.coreKnown = false, false
		sec := a.secret
		oldState := a.state
		msg := sanitizeKernelText(err.Error(), sec)
		a.lastError = msg
		if oldState == StateRunning || oldState == StateStarting || oldState == "" {
			a.state = StateDegraded
		}
		newState := a.state
		st := a.snapshotLocked()
		st.Connected = false
		st.Error = msg
		changed := oldState != newState
		cb := a.opts.OnStateChange
		a.mu.Unlock()
		if changed && cb != nil {
			cb(newState)
		}
		return st, errors.New(msg)
	}

	st, changed, newState, clientChanged, newClient, stale := a.applyServiceStatusIfGen(reqGen, svcSt)
	if stale {
		return st, nil
	}
	if changed && a.opts.OnStateChange != nil {
		a.opts.OnStateChange(newState)
	}
	if clientChanged && a.opts.OnClientChange != nil {
		a.opts.OnClientChange(newClient)
	}
	return st, nil
}

// Start reads config bytes locally (never forwarding user-space paths) and starts the service-managed kernel.
func (a *ServiceMihomoAdapter) Start(ctx context.Context) error {
	if a.svc == nil {
		return errors.New("service client is nil")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	mixedPort := a.mixedPort
	cached := cloneBytes(a.lastConfigYAML)
	activePath := a.activeConfigPath
	oldSec := a.secret
	a.mu.RUnlock()

	var cfgYAML []byte
	if activePath != "" && isRegularFile(activePath) {
		raw, err := os.ReadFile(activePath)
		if err != nil {
			msg := sanitizeKernelText(fmt.Sprintf("read active config: %s", err.Error()), oldSec)
			a.setLastError(msg, oldSec)
			return errors.New(msg)
		}
		cfgYAML = raw
	} else if len(cached) > 0 {
		cfgYAML = cached
	} else if activePath != "" {
		raw, err := os.ReadFile(activePath)
		if err != nil {
			msg := sanitizeKernelText(fmt.Sprintf("read active config: %s", err.Error()), oldSec)
			a.setLastError(msg, oldSec)
			return errors.New(msg)
		}
		cfgYAML = raw
	}

	a.mu.Lock()
	a.gen++
	// A cold start must not delegate network takeover to subscription YAML.
	// A controlled restart retains the last known service state.
	tun := a.tunEnabled
	a.mu.Unlock()

	svcSt, err := a.svc.Start(ctx, cfgYAML, mixedPort, &tun)
	if err != nil {
		msg := sanitizeKernelText(err.Error(), oldSec)
		a.setLastError(msg, oldSec)
		return errors.New(msg)
	}

	if len(cfgYAML) > 0 {
		a.mu.Lock()
		a.lastConfigYAML = cloneBytes(cfgYAML)
		a.mu.Unlock()
	}

	_, changed, newState, clientChanged, newClient := a.applyServiceStatus(svcSt)
	if changed && a.opts.OnStateChange != nil {
		a.opts.OnStateChange(newState)
	}
	if clientChanged && a.opts.OnClientChange != nil {
		a.opts.OnClientChange(newClient)
	}
	a.logf("info", "service kernel started pid=%d controller=%s tun=%v", svcSt.PID, sanitizeControllerURL(svcSt.ControllerURL), svcSt.TUNEnabled)
	return nil
}

// Stop stops the service-managed kernel and clears the ephemeral in-memory client credentials.
func (a *ServiceMihomoAdapter) Stop(ctx context.Context) error {
	if a.svc == nil {
		return errors.New("service client is nil")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	oldSec := a.secret
	a.mu.RUnlock()

	if err := a.svc.Stop(ctx); err != nil {
		msg := sanitizeKernelText(err.Error(), oldSec)
		a.setLastError(msg, oldSec)
		return errors.New(msg)
	}

	a.mu.Lock()
	a.gen++
	changed := a.state != StateStopped
	clientChanged := a.client != nil
	a.state = StateStopped
	a.client = nil
	a.secret = ""
	a.baseURL = ""
	a.pid = 0
	a.tunEnabled = false
	a.lastError = ""
	a.portAutoShifted = a.preferredPort > 0 && a.mixedPort != a.preferredPort
	a.mu.Unlock()

	if changed && a.opts.OnStateChange != nil {
		a.opts.OnStateChange(StateStopped)
	}
	if clientChanged && a.opts.OnClientChange != nil {
		a.opts.OnClientChange(nil)
	}
	a.logf("info", "service kernel stopped")
	return nil
}

// Reload reads configPath locally as YAML bytes and pushes the content to the service over IPC.
func (a *ServiceMihomoAdapter) Reload(ctx context.Context, configPath string) error {
	return a.ReloadConfig(ctx, configPath)
}

// ReloadConfig reads configPath locally and streams the raw YAML bytes to starline-svc.
// The user-space file path itself is never sent to the SYSTEM service.
func (a *ServiceMihomoAdapter) ReloadConfig(ctx context.Context, configPath string) error {
	src := strings.TrimSpace(configPath)
	if src == "" {
		return errors.New("config path cannot be empty")
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	if err := a.ReloadBytes(ctx, raw); err != nil {
		return err
	}
	a.mu.Lock()
	a.activeConfigPath = src
	a.mu.Unlock()
	return nil
}

// ReloadBytes pushes YAML configuration bytes directly to the privileged service over IPC.
func (a *ServiceMihomoAdapter) ReloadBytes(ctx context.Context, configYAML []byte) error {
	if a.svc == nil {
		return errors.New("service client is nil")
	}
	if len(bytes.TrimSpace(configYAML)) == 0 {
		return errors.New("config YAML cannot be empty")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	oldSec := a.secret
	prevYAML := cloneBytes(a.lastConfigYAML)
	a.mu.RUnlock()

	payload := cloneBytes(configYAML)
	svcSt, err := a.svc.Reload(ctx, payload)
	if err != nil {
		msg := sanitizeKernelText(err.Error(), oldSec)
		a.setLastError(msg, oldSec)
		return errors.New(msg)
	}

	a.mu.Lock()
	a.gen++
	if len(prevYAML) > 0 {
		a.lastGoodYAML = prevYAML
	}
	a.lastConfigYAML = payload
	a.mu.Unlock()

	_, changed, newState, clientChanged, newClient := a.applyServiceStatus(svcSt)
	if changed && a.opts.OnStateChange != nil {
		a.opts.OnStateChange(newState)
	}
	if clientChanged && a.opts.OnClientChange != nil {
		a.opts.OnClientChange(newClient)
	}
	a.logf("info", "service kernel reloaded (%d bytes)", len(payload))
	return nil
}

// SetTUN forwards TUN enable/disable requests directly to the privileged service.
func (a *ServiceMihomoAdapter) SetTUN(ctx context.Context, enabled bool) error {
	if a.svc == nil {
		return errors.New("service client is nil")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	oldSec := a.secret
	a.mu.RUnlock()

	a.mu.Lock()
	a.gen++
	a.mu.Unlock()

	svcSt, err := a.svc.SetTUN(ctx, enabled)
	// A status poll begun during the toggle must not later overwrite the result.
	a.mu.Lock()
	a.gen++
	a.mu.Unlock()
	if err != nil {
		msg := sanitizeKernelText(err.Error(), oldSec)
		// A failed IPC exchange may have changed the live adapter. Reconcile even
		// when the caller stopped waiting, but do not retry the mutation.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_, statusErr := a.Status(check)
		cancel()
		if statusErr != nil {
			msg += "; TUN status could not be verified"
		}
		a.setLastError(msg, oldSec)
		return errors.New(msg)
	}

	_, changed, newState, clientChanged, newClient := a.applyServiceStatus(svcSt)
	if changed && a.opts.OnStateChange != nil {
		a.opts.OnStateChange(newState)
	}
	if clientChanged && a.opts.OnClientChange != nil {
		a.opts.OnClientChange(newClient)
	}
	if svcSt.TUNEnabled != enabled || (enabled && !svcSt.Running) {
		msg := fmt.Sprintf("service did not confirm TUN change (running=%t, requested=%t, reported=%t)", svcSt.Running, enabled, svcSt.TUNEnabled)
		a.setLastError(msg, svcSt.Secret)
		return errors.New(msg)
	}
	a.logf("info", "service kernel tun set enabled=%v", svcSt.TUNEnabled)
	return nil
}

// Rollback pushes the previous in-memory YAML snapshot back to the service over IPC.
func (a *ServiceMihomoAdapter) Rollback(ctx context.Context) error {
	if a.svc == nil {
		return errors.New("service client is nil")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	prev := cloneBytes(a.lastGoodYAML)
	oldSec := a.secret
	a.mu.RUnlock()

	if len(prev) == 0 {
		return errors.New("no previous config snapshot available for rollback")
	}

	a.mu.Lock()
	a.gen++
	a.mu.Unlock()

	svcSt, err := a.svc.Reload(ctx, prev)
	if err != nil {
		msg := sanitizeKernelText(err.Error(), oldSec)
		a.setLastError(msg, oldSec)
		return errors.New(msg)
	}

	a.mu.Lock()
	a.lastConfigYAML = prev
	a.mu.Unlock()

	_, changed, newState, clientChanged, newClient := a.applyServiceStatus(svcSt)
	if changed && a.opts.OnStateChange != nil {
		a.opts.OnStateChange(newState)
	}
	if clientChanged && a.opts.OnClientChange != nil {
		a.opts.OnClientChange(newClient)
	}
	return nil
}

// SwitchMixedPort persists a new mixed-port through the privileged service so the port
// survives subsequent reloads and restarts. Because starline-svc preserves its existing
// mixed-port during hot reloads, running kernels are restarted via svc.Start with the
// updated port and preserved TUN state.
func (a *ServiceMihomoAdapter) SwitchMixedPort(ctx context.Context, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid mixed-port: %d (must be 1..65535)", port)
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	state := a.state
	oldPort := a.mixedPort
	running := state == StateRunning || a.client != nil
	tunCur := a.tunEnabled
	sec := a.secret
	cachedYAML := cloneBytes(a.lastConfigYAML)
	activePath := a.activeConfigPath
	a.mu.RUnlock()

	if state == StateStarting {
		return ErrKernelStarting
	}

	if port == oldPort {
		return nil
	}
	if err := checkTCPPortAvailable(port); err != nil {
		return ErrPortInUse{Port: port}
	}

	baseYAML := cachedYAML
	if activePath != "" && isRegularFile(activePath) {
		raw, err := os.ReadFile(activePath)
		if err != nil {
			return fmt.Errorf("read active config: %w", err)
		}
		baseYAML = raw
	}

	var patched []byte
	if len(baseYAML) > 0 {
		var err error
		patched, err = patchMixedPortYAML(baseYAML, port)
		if err != nil {
			return fmt.Errorf("patch mixed-port YAML: %w", err)
		}
	}

	if running {
		if a.svc == nil {
			return ErrUnsupported
		}
		a.mu.Lock()
		a.gen++
		a.mu.Unlock()
		svcSt, err := a.svc.Start(ctx, patched, port, &tunCur)
		if err != nil {
			msg := sanitizeKernelText(err.Error(), sec)
			a.setLastError(msg, sec)
			return errors.New(msg)
		}
		// Immediately sync live controller credentials and port so any subsequent
		// mismatch/persist error cannot leave a.client stranded on the dead process.
		a.mu.Lock()
		if len(baseYAML) > 0 {
			a.lastGoodYAML = baseYAML
		}
		if len(patched) > 0 {
			a.lastConfigYAML = cloneBytes(patched)
		}
		if svcSt.MixedPort <= 0 {
			a.mixedPort = port
		}
		a.portAutoShifted = a.preferredPort > 0 && a.mixedPort != a.preferredPort
		a.mu.Unlock()
		_, changed, newState, clientChanged, newClient := a.applyServiceStatus(svcSt)
		if changed && a.opts.OnStateChange != nil {
			a.opts.OnStateChange(newState)
		}
		if clientChanged && a.opts.OnClientChange != nil {
			a.opts.OnClientChange(newClient)
		}
		if svcSt.MixedPort > 0 && svcSt.MixedPort != port {
			msg := fmt.Sprintf("service reported mixed-port %d after switching to %d", svcSt.MixedPort, port)
			a.setLastError(msg, svcSt.Secret)
			return errors.New(msg)
		}
		if activePath != "" && isRegularFile(activePath) && len(patched) > 0 {
			if err := atomicWriteFile(activePath, patched, 0o600); err != nil {
				msg := fmt.Sprintf("service switched mixed-port to %d, but failed to persist active.yaml: %s", port, sanitizeKernelText(err.Error(), svcSt.Secret))
				a.setLastError(msg, svcSt.Secret)
				return errors.New(msg)
			}
		}
		a.logf("info", "service kernel switched mixed-port from %d to %d", oldPort, port)
		return nil
	}

	if activePath != "" && isRegularFile(activePath) && len(patched) > 0 {
		if err := atomicWriteFile(activePath, patched, 0o600); err != nil {
			return fmt.Errorf("write active config: %w", err)
		}
	}
	a.mu.Lock()
	a.gen++
	if len(baseYAML) > 0 {
		a.lastGoodYAML = baseYAML
	}
	if len(patched) > 0 {
		a.lastConfigYAML = cloneBytes(patched)
	}
	a.mixedPort = port
	a.portAutoShifted = a.preferredPort > 0 && a.mixedPort != a.preferredPort
	a.mu.Unlock()
	a.logf("info", "service kernel mixed-port updated offline from %d to %d", oldPort, port)
	return nil
}

func patchMixedPortYAML(raw []byte, port int) ([]byte, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(raw)) == 0 {
		doc = yaml.Node{
			Kind:    yaml.DocumentNode,
			Content: []*yaml.Node{{Kind: yaml.MappingNode}},
		}
	} else {
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse YAML: %w", err)
		}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		doc = yaml.Node{
			Kind:    yaml.DocumentNode,
			Content: []*yaml.Node{{Kind: yaml.MappingNode}},
		}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("config root must be a YAML mapping")
	}
	setMappingScalar(root, "mixed-port", "!!int", fmt.Sprintf("%d", port))

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("encode YAML: %w", err)
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

// UpgradeKernel forwards a version-pinned kernel upgrade request to the privileged service.
func (a *ServiceMihomoAdapter) UpgradeKernel(ctx context.Context, version string) (ServiceUpgradeResult, error) {
	if a.svc == nil {
		return ServiceUpgradeResult{}, errors.New("service client is nil")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	oldSec := a.secret
	a.mu.RUnlock()

	res, err := a.svc.UpgradeKernel(ctx, strings.TrimSpace(version))
	if err != nil {
		msg := sanitizeKernelText(err.Error(), oldSec)
		a.setLastError(msg, oldSec)
		return ServiceUpgradeResult{}, errors.New(msg)
	}
	return res, nil
}

// UWPExempt forwards a Windows UWP loopback exemption request to the privileged service.
func (a *ServiceMihomoAdapter) UWPExempt(ctx context.Context, packageFamily string, enable bool) (ServiceUWPExemptResult, error) {
	if a.svc == nil {
		return ServiceUWPExemptResult{}, errors.New("service client is nil")
	}
	a.mu.RLock()
	oldSec := a.secret
	a.mu.RUnlock()

	res, err := a.svc.UWPExempt(ctx, strings.TrimSpace(packageFamily), enable)
	if err != nil {
		msg := sanitizeKernelText(err.Error(), oldSec)
		return ServiceUWPExemptResult{}, errors.New(msg)
	}
	return res, nil
}

func (a *ServiceMihomoAdapter) snapshotLocked() Status {
	st := Status{
		Mode:             "service",
		State:            a.state,
		Connected:        a.state == StateRunning && a.client != nil,
		Version:          a.kernelVersion,
		Meta:             a.meta,
		URL:              a.baseURL,
		MixedPort:        a.mixedPort,
		PreferredPort:    a.preferredPort,
		PortStrategy:     a.portStrategy,
		PortAutoShifted:  a.portAutoShifted,
		LastError:        a.lastError,
		ActiveConfigPath: a.activeConfigPath,
		Error:            a.lastError,
	}
	return st
}

func (a *ServiceMihomoAdapter) applyServiceStatus(svcSt ServiceStatus) (Status, bool, string, bool, *mihomo.Client) {
	st, changed, newState, clientChanged, newClient, _ := a.applyServiceStatusLocked(false, 0, svcSt)
	return st, changed, newState, clientChanged, newClient
}

func (a *ServiceMihomoAdapter) applyServiceStatusIfGen(reqGen uint64, svcSt ServiceStatus) (Status, bool, string, bool, *mihomo.Client, bool) {
	return a.applyServiceStatusLocked(true, reqGen, svcSt)
}

func (a *ServiceMihomoAdapter) applyServiceStatusLocked(checkGen bool, reqGen uint64, svcSt ServiceStatus) (Status, bool, string, bool, *mihomo.Client, bool) {
	state := strings.TrimSpace(svcSt.State)
	if state == "" {
		if svcSt.Running {
			state = StateRunning
		} else {
			state = StateStopped
		}
	}

	ctrlURL := strings.TrimRight(strings.TrimSpace(svcSt.ControllerURL), "/")
	sec := svcSt.Secret
	sanitizedErr := sanitizeKernelText(svcSt.LastError, sec)

	a.mu.Lock()
	if checkGen && a.gen != reqGen {
		st := a.snapshotLocked()
		a.mu.Unlock()
		return st, false, st.State, false, nil, true
	}
	oldState := a.state
	oldClient := a.client
	a.state = state
	a.pid = svcSt.PID
	a.tunEnabled = svcSt.TUNEnabled
	a.kernelVersion = svcSt.KernelVersion
	a.meta = svcSt.Meta
	a.coreKnown = svcSt.CoreAvailable != nil
	a.coreAvailable = a.coreKnown && *svcSt.CoreAvailable
	if svcSt.ServiceVersion != "" {
		a.serviceVersion = svcSt.ServiceVersion
	}
	if svcSt.ProtocolVersion > 0 {
		a.protocolVersion = svcSt.ProtocolVersion
	}
	if svcSt.Capabilities != nil {
		a.capabilities = append([]string(nil), svcSt.Capabilities...)
	}
	if svcSt.MixedPort > 0 && svcSt.MixedPort <= 65535 {
		a.mixedPort = svcSt.MixedPort
	}
	a.portAutoShifted = a.preferredPort > 0 && a.mixedPort != a.preferredPort
	a.lastError = sanitizedErr
	if len(svcSt.Warnings) > 0 {
		a.warnings = append([]string(nil), svcSt.Warnings...)
	} else {
		a.warnings = nil
	}

	if svcSt.Running && ctrlURL != "" && isLoopbackControllerURL(ctrlURL) {
		if ctrlURL != a.baseURL || sec != a.secret || a.client == nil {
			a.baseURL = ctrlURL
			a.secret = sec
			a.client = mihomo.NewClient(ctrlURL, sec)
		}
	} else if !svcSt.Running {
		a.baseURL = ""
		a.secret = ""
		a.client = nil
	} else if ctrlURL != "" && !isLoopbackControllerURL(ctrlURL) {
		// Fail closed: refuse to send ephemeral bearer credentials to a non-loopback endpoint.
		msg := "refused non-loopback controller URL from service"
		a.lastError = msg
		a.baseURL = ""
		a.secret = ""
		a.client = nil
	}

	newClient := a.client
	st := a.snapshotLocked()
	st.Connected = svcSt.Running && newClient != nil
	changed := oldState != a.state
	clientChanged := oldClient != newClient
	a.mu.Unlock()
	return st, changed, state, clientChanged, newClient, false
}

func (a *ServiceMihomoAdapter) setLastError(msg, secret string) {
	clean := sanitizeKernelText(msg, secret)
	a.mu.Lock()
	a.lastError = clean
	a.mu.Unlock()
}

func (a *ServiceMihomoAdapter) logf(level, format string, args ...any) {
	if a.opts.Logger == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	a.mu.RLock()
	sec := a.secret
	a.mu.RUnlock()
	a.opts.Logger(level, sanitizeKernelText(msg, sec))
}

func isLoopbackControllerURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

func sanitizeControllerURL(raw string) string {
	if !isLoopbackControllerURL(raw) {
		return "[invalid-controller-url]"
	}
	return raw
}

func cloneBytes(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}
