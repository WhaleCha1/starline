package kernel

import (
	"context"
	"errors"
	"sync"

	"starline/internal/mihomo"
)

type pidReader interface {
	PID() int
}

type tunReader interface {
	TUNEnabled() bool
}

type serviceVersionReader interface {
	ServiceVersion() string
}

type portPolicyController interface {
	SetPortPolicy(strategy string, preferredPort int)
	PortPolicy() (strategy string, preferredPort int, autoShifted bool)
}

type kernelUpgrader interface {
	UpgradeKernel(ctx context.Context, version string) (ServiceUpgradeResult, error)
}

type uwpExempter interface {
	UWPExempt(ctx context.Context, packageFamily string, enable bool) (ServiceUWPExemptResult, error)
}

// Compile-time assertions for adapter capabilities bridged by SwitchableManager.
var (
	_ Manager              = (*SwitchableManager)(nil)
	_ pidReader            = (*ManagedMihomoAdapter)(nil)
	_ pidReader            = (*ServiceMihomoAdapter)(nil)
	_ pidReader            = (*SwitchableManager)(nil)
	_ tunReader            = (*ServiceMihomoAdapter)(nil)
	_ tunReader            = (*SwitchableManager)(nil)
	_ portPolicyController = (*ManagedMihomoAdapter)(nil)
	_ portPolicyController = (*SwitchableManager)(nil)
	_ kernelUpgrader       = (*ServiceMihomoAdapter)(nil)
	_ kernelUpgrader       = (*SwitchableManager)(nil)
	_ uwpExempter          = (*ServiceMihomoAdapter)(nil)
	_ uwpExempter          = (*SwitchableManager)(nil)
)

// ErrNoKernelManager is returned when SwitchableManager has no active underlying Manager.
var ErrNoKernelManager = errors.New("kernel manager is not configured")

// SwitchableManager is a concurrency-safe wrapper around any kernel.Manager so
// callers can hot-swap between ManagedMihomoAdapter and ServiceMihomoAdapter
// at runtime without restarting the daemon. The lock is never held across I/O.
type SwitchableManager struct {
	mu  sync.RWMutex
	cur Manager
}

// NewSwitchableManager wraps initial (may be nil) in a hot-swappable Manager.
func NewSwitchableManager(initial Manager) *SwitchableManager {
	return &SwitchableManager{cur: initial}
}

// Current returns the currently active underlying Manager (may be nil).
func (s *SwitchableManager) Current() Manager {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Swap atomically replaces the underlying Manager with next and returns the previous one.
func (s *SwitchableManager) Swap(next Manager) (prev Manager) {
	s.mu.Lock()
	prev = s.cur
	s.cur = next
	s.mu.Unlock()
	return prev
}

func (s *SwitchableManager) Mode() string {
	cur := s.Current()
	if cur == nil {
		return ""
	}
	return cur.Mode()
}

func (s *SwitchableManager) ProxyURL() string {
	cur := s.Current()
	if cur == nil {
		return ""
	}
	return cur.ProxyURL()
}

func (s *SwitchableManager) Capabilities() Capabilities {
	cur := s.Current()
	if cur == nil {
		return Capabilities{}
	}
	return cur.Capabilities()
}

func (s *SwitchableManager) Status(ctx context.Context) (Status, error) {
	cur := s.Current()
	if cur == nil {
		return Status{
			State:     StateStopped,
			LastError: ErrNoKernelManager.Error(),
			Error:     ErrNoKernelManager.Error(),
		}, ErrNoKernelManager
	}
	return cur.Status(ctx)
}

func (s *SwitchableManager) Client() *mihomo.Client {
	cur := s.Current()
	if cur == nil {
		return nil
	}
	return cur.Client()
}

func (s *SwitchableManager) Start(ctx context.Context) error {
	cur := s.Current()
	if cur == nil {
		return ErrNoKernelManager
	}
	return cur.Start(ctx)
}

func (s *SwitchableManager) Stop(ctx context.Context) error {
	cur := s.Current()
	if cur == nil {
		return ErrNoKernelManager
	}
	return cur.Stop(ctx)
}

func (s *SwitchableManager) Reload(ctx context.Context, configPath string) error {
	cur := s.Current()
	if cur == nil {
		return ErrNoKernelManager
	}
	return cur.Reload(ctx, configPath)
}

func (s *SwitchableManager) ReloadConfig(ctx context.Context, configPath string) error {
	cur := s.Current()
	if cur == nil {
		return ErrNoKernelManager
	}
	return cur.ReloadConfig(ctx, configPath)
}

func (s *SwitchableManager) SetTUN(ctx context.Context, enabled bool) error {
	cur := s.Current()
	if cur == nil {
		return ErrNoKernelManager
	}
	return cur.SetTUN(ctx, enabled)
}

func (s *SwitchableManager) MixedPort() int {
	cur := s.Current()
	if cur == nil {
		return 0
	}
	return cur.MixedPort()
}

func (s *SwitchableManager) ActiveConfigPath() string {
	cur := s.Current()
	if cur == nil {
		return ""
	}
	return cur.ActiveConfigPath()
}

func (s *SwitchableManager) LastGoodPath() string {
	cur := s.Current()
	if cur == nil {
		return ""
	}
	return cur.LastGoodPath()
}

func (s *SwitchableManager) Rollback(ctx context.Context) error {
	cur := s.Current()
	if cur == nil {
		return ErrNoKernelManager
	}
	return cur.Rollback(ctx)
}

func (s *SwitchableManager) SwitchMixedPort(ctx context.Context, port int) error {
	cur := s.Current()
	if cur == nil {
		return ErrNoKernelManager
	}
	return cur.SwitchMixedPort(ctx, port)
}

// PID forwards to the current Manager if it exposes PID(), otherwise returns 0.
func (s *SwitchableManager) PID() int {
	cur := s.Current()
	if r, ok := cur.(pidReader); ok {
		return r.PID()
	}
	return 0
}

// TUNEnabled forwards to the current Manager if it exposes TUNEnabled(), otherwise returns false.
func (s *SwitchableManager) TUNEnabled() bool {
	cur := s.Current()
	if r, ok := cur.(tunReader); ok {
		return r.TUNEnabled()
	}
	return false
}

// ServiceVersion forwards to the current Manager if it exposes ServiceVersion(), otherwise returns "".
func (s *SwitchableManager) ServiceVersion() string {
	cur := s.Current()
	if r, ok := cur.(serviceVersionReader); ok {
		return r.ServiceVersion()
	}
	return ""
}

// SetPortPolicy forwards to the current Manager if it supports port policies.
func (s *SwitchableManager) SetPortPolicy(strategy string, preferredPort int) {
	cur := s.Current()
	if c, ok := cur.(interface{ SetPortPolicy(string, int) }); ok {
		c.SetPortPolicy(strategy, preferredPort)
	}
}

// PortPolicy forwards to the current Manager if it supports port policies.
// Otherwise it falls back to (PortStrategyAutoFallback, MixedPort, false).
func (s *SwitchableManager) PortPolicy() (strategy string, preferredPort int, autoShifted bool) {
	cur := s.Current()
	if c, ok := cur.(interface{ PortPolicy() (string, int, bool) }); ok {
		return c.PortPolicy()
	}
	if cur == nil {
		return PortStrategyAutoFallback, 0, false
	}
	return PortStrategyAutoFallback, cur.MixedPort(), false
}

// UpgradeKernel forwards to the current Manager if supported, otherwise returns ErrUnsupported.
func (s *SwitchableManager) UpgradeKernel(ctx context.Context, version string) (ServiceUpgradeResult, error) {
	cur := s.Current()
	if cur == nil {
		return ServiceUpgradeResult{}, ErrNoKernelManager
	}
	u, ok := cur.(kernelUpgrader)
	if !ok {
		return ServiceUpgradeResult{}, ErrUnsupported
	}
	return u.UpgradeKernel(ctx, version)
}

// UWPExempt forwards to the current Manager if supported, otherwise returns ErrUnsupported.
func (s *SwitchableManager) UWPExempt(ctx context.Context, packageFamily string, enable bool) (ServiceUWPExemptResult, error) {
	cur := s.Current()
	if cur == nil {
		return ServiceUWPExemptResult{}, ErrNoKernelManager
	}
	u, ok := cur.(uwpExempter)
	if !ok {
		return ServiceUWPExemptResult{}, ErrUnsupported
	}
	return u.UWPExempt(ctx, packageFamily, enable)
}
