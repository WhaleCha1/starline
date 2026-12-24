package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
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
	return kernel.ServiceStatus{
		Running:        s.Running,
		State:          s.State,
		PID:            s.PID,
		ControllerURL:  s.ControllerURL,
		Secret:         s.Secret,
		MixedPort:      s.MixedPort,
		TUNEnabled:     s.TUNEnabled,
		KernelVersion:  s.KernelVersion,
		Meta:           s.Meta,
		LastError:      s.LastError,
		ServiceVersion: s.ServiceVersion,
		Warnings:       append([]string(nil), s.Warnings...),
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
	cmd        *cobra.Command
	cfg        config.Config
	dataDir    string
	coreDir    string
	configDir  string
	st         *store.Store
	logMgr     *logging.Manager
	onClientFn func(*mihomo.Client)
}

// initKernelManager selects external, privileged service, or userspace managed Mihomo mode.
// Portable mode and STARLINE_NO_SERVICE=1 always stay in userspace managed mode.
func initKernelManager(ctx context.Context, o kernelInitOptions) (kernel.Manager, bool) {
	explicitExternal := envFlagTrue("STARLINE_EXTERNAL")
	explicitMihomoURL := o.cmd.Flags().Changed("mihomo-url") || strings.TrimSpace(os.Getenv("STARLINE_MIHOMO_URL")) != ""
	resolvedExe := kernel.ResolveExePath(o.cfg.MihomoExePath, o.dataDir)
	useExternal := explicitExternal || (explicitMihomoURL && resolvedExe == "")

	if useExternal {
		mgr := kernel.NewExternalMihomoAdapter(mihomo.NewClient(o.cfg.MihomoURL, o.cfg.Secret), o.cfg.MihomoURL).WithProxyURL(o.cfg.ProxyURL)
		o.logMgr.Info("system", fmt.Sprintf("kernel mode=external (controller=%s)", o.cfg.MihomoURL))
		return mgr, false
	}

	mixedPort := parsePortFromURL(o.cfg.ProxyURL, kernel.DefaultMixedPort)
	if !o.cmd.Flags().Changed("proxy-url") && strings.TrimSpace(os.Getenv("STARLINE_PROXY_URL")) == "" {
		if saved, found, gErr := o.st.GetAppState(ctx, "mixed_port"); gErr == nil && found {
			if p, pErr := strconv.Atoi(strings.TrimSpace(saved)); pErr == nil && p > 0 && p <= 65535 {
				mixedPort = p
			}
		}
	}
	ctrlPort := parsePortFromURL(o.cfg.MihomoURL, kernel.DefaultControllerPort)

	var kernelMgr kernel.Manager
	onStateChange := func(state string) {
		o.logMgr.Info("kernel", fmt.Sprintf("kernel state -> %s", state))
		if state == kernel.StateRunning {
			o.onClientFn(kernelMgr.Client())
		} else if state == kernel.StateStopped || state == kernel.StateDegraded {
			o.onClientFn(nil)
		}
	}
	kernelLogger := func(level, msg string) {
		o.logMgr.Emit("kernel", level, msg)
	}

	serviceAvailable := false
	// Only opt into ServiceMihomoAdapter when an installed starline-svc pipe explicitly responds.
	if !o.cfg.Portable && !envFlagTrue("STARLINE_NO_SERVICE") {
		svcClient := svcpipc.NewClient(svcpipc.ClientOptions{
			PipeName: svcproto.DefaultPipeName,
			Timeout:  800 * time.Millisecond,
		})
		probeCtx, probeCancel := context.WithTimeout(ctx, 800*time.Millisecond)
		if svcSt, probeErr := svcClient.Status(probeCtx); probeErr == nil {
			serviceAvailable = true
			activeCfg := filepath.Join(o.configDir, "active.yaml")
			kernelMgr = kernel.NewServiceMihomoAdapter(svcpipcKernelClient{c: svcClient}, kernel.ServiceAdapterOptions{
				MixedPort:        mixedPort,
				ActiveConfigPath: activeCfg,
				Logger:           kernelLogger,
				OnStateChange:    onStateChange,
			})
			o.logMgr.Info("system", fmt.Sprintf("kernel mode=service (pipe=%s, state=%s, tun_enabled=%v)", svcproto.DefaultPipeName, svcSt.State, svcSt.TUNEnabled))
		} else {
			o.logMgr.Info("system", "starline-svc pipe unavailable; falling back to managed userspace kernel")
		}
		probeCancel()
	}

	if kernelMgr == nil {
		kernelMgr = kernel.NewManagedMihomoAdapter(kernel.ManagedOptions{
			ExePath:        o.cfg.MihomoExePath,
			DataDir:        o.dataDir,
			WorkDir:        o.coreDir,
			ConfigDir:      o.configDir,
			MixedPort:      mixedPort,
			ControllerPort: ctrlPort,
			Logger:         kernelLogger,
			OnStateChange:  onStateChange,
		})
		if resolvedExe == "" {
			o.logMgr.Info("system", fmt.Sprintf("kernel mode=managed (state=stopped, place mihomo binary under %s)", o.coreDir))
		} else {
			o.logMgr.Info("system", fmt.Sprintf("kernel mode=managed (exe=%s, mixed_port=%d)", resolvedExe, mixedPort))
		}
	}

	return kernelMgr, serviceAvailable
}
