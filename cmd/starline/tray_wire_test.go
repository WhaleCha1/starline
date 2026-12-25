package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
)

type stubKernelManager struct {
	status kernel.Status
	err    error
}

func (s *stubKernelManager) Mode() string                      { return s.status.Mode }
func (s *stubKernelManager) ProxyURL() string                  { return "" }
func (s *stubKernelManager) Capabilities() kernel.Capabilities { return kernel.Capabilities{} }
func (s *stubKernelManager) Status(context.Context) (kernel.Status, error) {
	return s.status, s.err
}
func (s *stubKernelManager) Client() *mihomo.Client              { return nil }
func (s *stubKernelManager) Start(context.Context) error         { return nil }
func (s *stubKernelManager) Stop(context.Context) error          { return nil }
func (s *stubKernelManager) Reload(context.Context, string) error { return nil }
func (s *stubKernelManager) ReloadConfig(context.Context, string) error {
	return nil
}
func (s *stubKernelManager) SetTUN(context.Context, bool) error          { return nil }
func (s *stubKernelManager) MixedPort() int                              { return 0 }
func (s *stubKernelManager) ActiveConfigPath() string                    { return "" }
func (s *stubKernelManager) LastGoodPath() string                        { return "" }
func (s *stubKernelManager) Rollback(context.Context) error              { return nil }
func (s *stubKernelManager) SwitchMixedPort(context.Context, int) error  { return nil }

func TestTrayOnHealthCheckPreservesRoutingMode(t *testing.T) {
	logMgr, err := logging.NewManager(t.TempDir(), "info")
	if err != nil {
		t.Fatalf("logging.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = logMgr.Close() })

	for _, adapterMode := range []string{"service", "managed", "external"} {
		t.Run(adapterMode, func(t *testing.T) {
			var currentMode atomic.Value
			currentMode.Store("rule")

			var tooltip string
			cfg := buildTrayConfig(context.Background(), trayWiring{
				kernelMgr: &stubKernelManager{
					status: kernel.Status{
						Mode:      adapterMode,
						State:     kernel.StateRunning,
						Connected: true,
						Version:   "v1.19.0",
					},
				},
				logMgr:      logMgr,
				currentMode: &currentMode,
			}, func(tip string) {
				tooltip = tip
			})

			cfg.OnHealthCheck()

			if got, _ := currentMode.Load().(string); got != "rule" {
				t.Fatalf("currentMode overwritten: got %q, want %q", got, "rule")
			}
			if got := cfg.CurrentMode(); got != "rule" {
				t.Fatalf("CurrentMode() got %q, want %q", got, "rule")
			}
			if !strings.Contains(tooltip, adapterMode) || !strings.Contains(tooltip, "v1.19.0") {
				t.Fatalf("tooltip %q missing runtime mode %q or version", tooltip, adapterMode)
			}
		})
	}
}
