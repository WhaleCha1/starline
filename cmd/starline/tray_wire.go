package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"starline/internal/kernel"
	"starline/internal/logging"
	"starline/internal/redact"
	"starline/internal/store"
	"starline/internal/sysproxy"
	"starline/internal/winapp"
)

type trayWiring struct {
	dashboardURL        string
	dataDir             string
	logDir              string
	fallbackProxyURL    string
	kernelMgr           kernel.Manager
	sysProxyMgr         *sysproxy.Manager
	st                  *store.Store
	logMgr              *logging.Manager
	currentMode         *atomic.Value
	safeDisableSysProxy func()
	stop                context.CancelFunc
}

func startTray(ctx context.Context, w trayWiring) *winapp.Tray {
	var tray *winapp.Tray
	tray = winapp.NewTrayWithConfig("Starline — 网络路由工作台", buildTrayConfig(ctx, w, func(tip string) {
		if tray != nil {
			tray.UpdateTooltip(tip)
		}
	}))
	if err := tray.Start(); err != nil {
		w.logMgr.Warn("system", fmt.Sprintf("system tray disabled: %v", err))
		return nil
	}
	go syncTrayState(ctx, tray, w)
	return tray
}

func buildTrayConfig(ctx context.Context, w trayWiring, updateTooltip func(string)) winapp.TrayConfig {
	return winapp.TrayConfig{
		OnOpenDashboard: func() {
			if err := winapp.OpenNativeWindow(w.dashboardURL, w.dataDir); err != nil {
				w.logMgr.Warn("system", fmt.Sprintf("open dashboard failed: %v", err))
			}
		},
		OnSwitchMode: func(mode string) {
			mc := w.kernelMgr.Client()
			if mc == nil {
				w.logMgr.Warn("system", "tray switch mode ignored: kernel client not active")
				return
			}
			mctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			prev, _ := w.currentMode.Load().(string)
			start := time.Now()
			err := mc.PatchMode(mctx, mode)
			result := "ok"
			errMsg := ""
			if err != nil {
				result = "err"
				errMsg = redact.Text(err.Error())
				w.logMgr.Warn("system", fmt.Sprintf("tray switch mode to %s failed: %s", mode, errMsg))
			} else {
				w.currentMode.Store(mode)
				w.logMgr.Info("system", fmt.Sprintf("tray switched mode: %s -> %s", prev, mode))
			}
			_, _ = w.st.InsertControlAudit(context.Background(), store.ControlAuditRecord{
				TS:         time.Now().UTC(),
				Actor:      "ui",
				Action:     "tray_set_mode",
				Target:     mode,
				BeforeJSON: fmt.Sprintf(`{"mode":%q}`, prev),
				AfterJSON:  fmt.Sprintf(`{"mode":%q}`, mode),
				Result:     result,
				ElapsedMS:  time.Since(start).Milliseconds(),
				ErrorMsg:   errMsg,
			})
		},
		OnHealthCheck: func() {
			hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			status, err := w.kernelMgr.Status(hctx)
			if err != nil || !status.Connected {
				if updateTooltip != nil {
					updateTooltip(fmt.Sprintf("starline — 内核 %s", status.State))
				}
				w.logMgr.Warn("system", fmt.Sprintf("tray health check: kernel disconnected (state=%s)", status.State))
				return
			}
			// status.Mode is the kernel adapter mode (managed/service/external), not the routing mode.
			if updateTooltip != nil {
				updateTooltip(fmt.Sprintf("starline — %s | Mihomo %s", status.Mode, status.Version))
			}
			w.logMgr.Info("system", fmt.Sprintf("tray health check: ok (kernel_mode=%s, version=%s)", status.Mode, status.Version))
		},
		OnOpenLogs: func() {
			if err := winapp.OpenFolder(w.logDir); err != nil {
				w.logMgr.Warn("system", fmt.Sprintf("open logs folder failed: %v", err))
			}
		},
		OnToggleSysProxy: func() {
			stProxy, err := w.sysProxyMgr.Status()
			if err != nil {
				w.logMgr.Warn("system", fmt.Sprintf("tray sysproxy status failed: %v", err))
				return
			}
			if stProxy.Dirty && stProxy.Enabled {
				if err := w.sysProxyMgr.Disable(); err != nil {
					w.logMgr.Warn("system", fmt.Sprintf("tray sysproxy disable failed: %v", err))
					return
				}
				w.logMgr.Info("system", "tray disabled system proxy")
				return
			}
			mp := w.kernelMgr.MixedPort()
			if mp <= 0 {
				mp = parsePortFromURL(w.fallbackProxyURL, kernel.DefaultMixedPort)
			}
			server := fmt.Sprintf("127.0.0.1:%d", mp)
			if err := w.sysProxyMgr.Enable(server, sysproxy.DefaultBypass); err != nil {
				w.logMgr.Warn("system", fmt.Sprintf("tray sysproxy enable failed: %v", err))
				return
			}
			w.logMgr.Info("system", fmt.Sprintf("tray enabled system proxy (%s)", server))
		},
		OnResume: func() {
			w.logMgr.Info("system", "system resumed from sleep; checking kernel status")
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if status, err := w.kernelMgr.Status(rctx); err == nil {
				w.logMgr.Info("system", fmt.Sprintf("post-resume kernel state=%s connected=%v", status.State, status.Connected))
			}
		},
		OnShutdown: func() {
			w.logMgr.Info("system", "WM_ENDSESSION received; restoring system proxy and shutting down")
			w.safeDisableSysProxy()
			if w.kernelMgr.Capabilities().ManageLifecycle {
				sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = w.kernelMgr.Stop(sctx)
				cancel()
			}
			w.stop()
		},
		OnQuit: func() {
			w.logMgr.Info("system", "tray quit requested")
			w.stop()
		},
		CurrentMode: func() string {
			if v, ok := w.currentMode.Load().(string); ok {
				return v
			}
			return "rule"
		},
		SysProxyEnabled: func() bool {
			stProxy, err := w.sysProxyMgr.Status()
			return err == nil && stProxy.Enabled
		},
	}
}

func syncTrayState(ctx context.Context, tray *winapp.Tray, w trayWiring) {
	if tray == nil || w.kernelMgr == nil {
		return
	}
	var lastTip string
	apply := func() {
		sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		st, err := w.kernelMgr.Status(sctx)
		cancel()

		nextState := winapp.TrayStateOffline
		nextTip := "Starline — 内核未启动"
		if err != nil {
			nextState = winapp.TrayStateWarn
			nextTip = "Starline — 状态异常"
		} else if st.Connected {
			nextState = winapp.TrayStateOnline
			mode := st.Mode
			if mode == "" {
				mode = "rule"
			}
			nextTip = fmt.Sprintf("Starline — 运行中 (%s)", mode)
		} else if st.State == kernel.StateDegraded || st.LastError != "" {
			nextState = winapp.TrayStateWarn
			nextTip = "Starline — 内核需关注"
		}
		tray.SetState(nextState)
		if nextTip != lastTip {
			lastTip = nextTip
			tray.UpdateTooltip(nextTip)
		}
	}

	apply()
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			apply()
		}
	}
}
