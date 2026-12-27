package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"starline/internal/api"
	"starline/internal/config"
	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/mihomo"
	"starline/internal/store"
	"starline/internal/svcpipc"
	"starline/internal/svcproto"
)

type svcpipcKernelClient struct {
	c *svcpipc.Client
}

func convertServiceStatus(s svcproto.StatusResult) kernel.ServiceStatus {
	var caps []string
	if s.Capabilities != nil {
		caps = append([]string(nil), s.Capabilities...)
	}
	return kernel.ServiceStatus{
		Running:         s.Running,
		CoreAvailable:   s.CoreAvailable,
		State:           s.State,
		PID:             s.PID,
		ControllerURL:   s.ControllerURL,
		Secret:          s.Secret,
		MixedPort:       s.MixedPort,
		TUNEnabled:      s.TUNEnabled,
		KernelVersion:   s.KernelVersion,
		Meta:            s.Meta,
		LastError:       s.LastError,
		ServiceVersion:  s.ServiceVersion,
		ProtocolVersion: s.ProtocolVersion,
		Capabilities:    caps,
		Warnings:        append([]string(nil), s.Warnings...),
	}
}

func (b svcpipcKernelClient) Status(ctx context.Context) (kernel.ServiceStatus, error) {
	res, err := b.c.Status(ctx)
	return convertServiceStatus(res), err
}

func (b svcpipcKernelClient) Start(ctx context.Context, configYAML []byte, mixedPort int, enableTUN *bool) (kernel.ServiceStatus, error) {
	res, err := b.c.Start(ctx, svcproto.StartParams{
		YAML:      configYAML,
		MixedPort: mixedPort,
		EnableTUN: enableTUN,
	})
	return convertServiceStatus(res), err
}

func (b svcpipcKernelClient) Stop(ctx context.Context) error {
	_, err := b.c.Stop(ctx)
	return err
}

func (b svcpipcKernelClient) Reload(ctx context.Context, configYAML []byte) (kernel.ServiceStatus, error) {
	res, err := b.c.Reload(ctx, configYAML)
	return convertServiceStatus(res), err
}

func (b svcpipcKernelClient) SetTUN(ctx context.Context, enabled bool) (kernel.ServiceStatus, error) {
	res, err := b.c.SetTUN(ctx, enabled)
	return convertServiceStatus(res), err
}

func (b svcpipcKernelClient) UpgradeKernel(ctx context.Context, version string) (kernel.ServiceUpgradeResult, error) {
	res, err := b.c.UpgradeKernel(ctx, version)
	return kernel.ServiceUpgradeResult{
		Version:         res.Version,
		PreviousVersion: res.PreviousVersion,
		Applied:         res.Applied,
	}, err
}

func (b svcpipcKernelClient) UWPExempt(ctx context.Context, packageFamily string, enable bool) (kernel.ServiceUWPExemptResult, error) {
	res, err := b.c.UWPExempt(ctx, packageFamily, enable)
	return kernel.ServiceUWPExemptResult{
		PackageFamily: res.PackageFamily,
		Enabled:       res.Enabled,
		Message:       res.Message,
	}, err
}

type kernelInitOptions struct {
	cmd              *cobra.Command
	cfg              config.Config
	dataDir          string
	coreDir          string
	configDir        string
	st               *store.Store
	logMgr           *logging.Manager
	automationCfg    api.AutomationConfig
	onClientFn       func(*mihomo.Client)
	onServiceAvailFn func(bool)
}

type kernelRuntime struct {
	manager          *kernel.SwitchableManager
	managed          *kernel.ManagedMihomoAdapter
	serviceAvailable bool
	externalMode     bool
	serviceDisabled  bool

	configDir        string
	logMgr           *logging.Manager
	onClientFn       func(*mihomo.Client)
	onServiceAvailFn func(bool)
	svcMu            sync.Mutex
}

func (r *kernelRuntime) setServiceAvailable(avail bool) {
	r.serviceAvailable = avail
	if r.onServiceAvailFn != nil {
		r.onServiceAvailFn(avail)
	}
}

func (r *kernelRuntime) makeStateHandler(owner func() kernel.Manager) func(state string) {
	return func(state string) {
		r.logMgr.Info("kernel", fmt.Sprintf("kernel state -> %s", state))
		cur := r.manager.Current()
		if cur == nil || cur != owner() {
			return
		}
		if state == kernel.StateRunning {
			r.onClientFn(cur.Client())
		} else if state == kernel.StateStopped || state == kernel.StateDegraded {
			r.onClientFn(nil)
		}
	}
}

func (r *kernelRuntime) newServiceAdapter(svcClient *svcpipc.Client, mixedPort int) *kernel.ServiceMihomoAdapter {
	var adapter *kernel.ServiceMihomoAdapter
	adapter = kernel.NewServiceMihomoAdapter(svcpipcKernelClient{c: svcClient}, kernel.ServiceAdapterOptions{
		MixedPort:        mixedPort,
		ActiveConfigPath: filepath.Join(r.configDir, "active.yaml"),
		Logger: func(level, msg string) {
			r.logMgr.Emit("kernel", level, msg)
		},
		OnStateChange: r.makeStateHandler(func() kernel.Manager { return adapter }),
		OnClientChange: func(mc *mihomo.Client) {
			cur := r.manager.Current()
			if cur == nil || cur != adapter {
				return
			}
			if r.onClientFn != nil {
				r.onClientFn(mc)
			}
		},
	})
	return adapter
}

const (
	serviceProbeTimeout = 800 * time.Millisecond
	serviceIPCTimeout   = 30 * time.Second
)

func newServiceIPCClient() *svcpipc.Client {
	return svcpipc.NewClient(svcpipc.ClientOptions{
		PipeName: svcproto.DefaultPipeName,
		Timeout:  serviceIPCTimeout,
	})
}

// TryConnectService probes the privileged service pipe and hot-swaps SwitchableManager
// from ManagedMihomoAdapter to ServiceMihomoAdapter when available (without restarting starline.exe).
func (r *kernelRuntime) TryConnectService(ctx context.Context) (bool, error) {
	r.svcMu.Lock()
	defer r.svcMu.Unlock()

	if r.externalMode || r.serviceDisabled {
		return false, nil
	}

	if cur := r.manager.Current(); cur != nil && cur.Mode() == "service" {
		pctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		st, err := cur.Status(pctx)
		cancel()
		if err != nil {
			return false, err
		}
		r.setServiceAvailable(true)
		if st.Connected {
			r.onClientFn(cur.Client())
		}
		return true, nil
	}

	svcClient := newServiceIPCClient()
	probeCtx, probeCancel := context.WithTimeout(ctx, serviceProbeTimeout)
	svcSt, probeErr := svcClient.Status(probeCtx)
	probeCancel()
	if probeErr != nil {
		return false, probeErr
	}

	if !svcSt.Running && svcSt.CoreAvailable != nil && !*svcSt.CoreAvailable {
		return false, fmt.Errorf("service kernel is missing, reinstall the service with a kernel before switching")
	}

	// Always stop the userspace managed kernel (even if still in StateStarting with PID==0)
	// before swapping to service mode so an in-flight async Start cannot spawn an orphan mihomo.exe.
	if r.managed != nil {
		sctx, scancel := context.WithTimeout(ctx, 5*time.Second)
		stopErr := r.managed.Stop(sctx)
		scancel()
		if stopErr != nil {
			r.logMgr.Warn("service", fmt.Sprintf("stopping managed kernel before service swap failed: %v", stopErr))
			return false, fmt.Errorf("stop managed kernel before switching to service mode: %w", stopErr)
		}
	}

	mixedPort := r.manager.MixedPort()
	if mixedPort <= 0 {
		mixedPort = kernel.DefaultMixedPort
	}
	svcAdapter := r.newServiceAdapter(svcClient, mixedPort)
	r.manager.Swap(svcAdapter)

	pctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	_, _ = svcAdapter.Status(pctx)
	cancel()

	r.setServiceAvailable(true)
	r.onClientFn(svcAdapter.Client())
	r.logMgr.Info("system", fmt.Sprintf("hot-switched kernel mode -> service (pipe=%s, state=%s, tun_enabled=%v)", svcproto.DefaultPipeName, svcSt.State, svcSt.TUNEnabled))
	return true, nil
}

// DisconnectToManaged hot-swaps SwitchableManager back from ServiceMihomoAdapter to ManagedMihomoAdapter.
func (r *kernelRuntime) DisconnectToManaged(ctx context.Context) {
	r.svcMu.Lock()
	defer r.svcMu.Unlock()

	if r.externalMode || r.managed == nil {
		return
	}
	cur := r.manager.Current()
	if cur != nil && cur.Mode() != "service" {
		r.setServiceAvailable(false)
		return
	}
	r.manager.Swap(r.managed)
	r.setServiceAvailable(false)
	r.onClientFn(r.managed.Client())
	r.logMgr.Info("system", "hot-switched kernel mode -> managed (userspace)")
}

// initKernelManager selects external, privileged service, or userspace managed Mihomo mode,
// wrapped in a thread-safe SwitchableManager for runtime hot-switching.
// Portable mode and STARLINE_NO_SERVICE=1 always stay in userspace managed mode.
func initKernelManager(ctx context.Context, o kernelInitOptions) *kernelRuntime {
	rt := &kernelRuntime{
		configDir:        o.configDir,
		logMgr:           o.logMgr,
		onClientFn:       o.onClientFn,
		onServiceAvailFn: o.onServiceAvailFn,
		serviceDisabled:  o.cfg.Portable || envFlagTrue("STARLINE_NO_SERVICE"),
	}

	explicitExternal := envFlagTrue("STARLINE_EXTERNAL")
	explicitMihomoURL := o.cmd.Flags().Changed("mihomo-url") || strings.TrimSpace(os.Getenv("STARLINE_MIHOMO_URL")) != ""
	resolvedExe := kernel.ResolveExePath(o.cfg.MihomoExePath, o.dataDir)
	useExternal := explicitExternal || (explicitMihomoURL && resolvedExe == "")

	if useExternal {
		ext := kernel.NewExternalMihomoAdapter(mihomo.NewClient(o.cfg.MihomoURL, o.cfg.Secret), o.cfg.MihomoURL).WithProxyURL(o.cfg.ProxyURL)
		rt.manager = kernel.NewSwitchableManager(ext)
		rt.externalMode = true
		o.logMgr.Info("system", fmt.Sprintf("kernel mode=external (controller=%s)", o.cfg.MihomoURL))
		return rt
	}

	preferredPort := o.automationCfg.PreferredPort
	if preferredPort <= 0 {
		preferredPort = parsePortFromURL(o.cfg.ProxyURL, kernel.DefaultMixedPort)
	}
	if o.cmd.Flags().Changed("proxy-url") || strings.TrimSpace(os.Getenv("STARLINE_PROXY_URL")) != "" {
		preferredPort = parsePortFromURL(o.cfg.ProxyURL, preferredPort)
	}
	portStrategy := kernel.NormalizePortStrategy(o.automationCfg.PortStrategy)
	ctrlPort := parsePortFromURL(o.cfg.MihomoURL, kernel.DefaultControllerPort)

	kernelLogger := func(level, msg string) {
		o.logMgr.Emit("kernel", level, msg)
	}

	var managed *kernel.ManagedMihomoAdapter
	rt.manager = kernel.NewSwitchableManager(nil)
	managed = kernel.NewManagedMihomoAdapter(kernel.ManagedOptions{
		ExePath:        o.cfg.MihomoExePath,
		DataDir:        o.dataDir,
		WorkDir:        o.coreDir,
		ConfigDir:      o.configDir,
		MixedPort:      preferredPort,
		PreferredPort:  preferredPort,
		PortStrategy:   portStrategy,
		ControllerPort: ctrlPort,
		Logger:         kernelLogger,
		OnStateChange:  rt.makeStateHandler(func() kernel.Manager { return managed }),
	})
	rt.managed = managed

	var initial kernel.Manager = managed
	// Only opt into ServiceMihomoAdapter when an installed starline-svc pipe explicitly responds.
	if !rt.serviceDisabled {
		svcClient := newServiceIPCClient()
		probeCtx, probeCancel := context.WithTimeout(ctx, serviceProbeTimeout)
		if svcSt, probeErr := svcClient.Status(probeCtx); probeErr == nil {
			rt.serviceAvailable = true
			initial = rt.newServiceAdapter(svcClient, preferredPort)
			o.logMgr.Info("system", fmt.Sprintf("kernel mode=service (pipe=%s, state=%s, tun_enabled=%v)", svcproto.DefaultPipeName, svcSt.State, svcSt.TUNEnabled))
		} else {
			o.logMgr.Info("system", "starline-svc pipe unavailable; falling back to managed userspace kernel")
		}
		probeCancel()
	}

	rt.manager.Swap(initial)
	if initial == managed {
		if resolvedExe == "" {
			o.logMgr.Info("system", fmt.Sprintf("kernel mode=managed (state=stopped, place mihomo binary under %s)", o.coreDir))
		} else {
			o.logMgr.Info("system", fmt.Sprintf("kernel mode=managed (exe=%s, preferred_port=%d, strategy=%s)", resolvedExe, preferredPort, portStrategy))
		}
	}

	return rt
}
