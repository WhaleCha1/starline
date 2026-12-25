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

const (
	trayPollVisibleInterval = 4 * time.Second
	trayPollHiddenInterval  = 8 * time.Second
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
	coord               *RuntimeCoordinator
	currentMode         *atomic.Value
	safeDisableSysProxy func()
	runExitCleanup      func(time.Duration)
	windowVisible       func() bool
	setWindowVisible    func(bool)
	spawnBG             func(func()) bool
	stop                context.CancelFunc
	refreshCh           chan struct{}
}

func (w trayWiring) routingMode() string {
	if w.coord != nil {
		return w.coord.RoutingMode()
	}
	if w.currentMode != nil {
		if v, ok := w.currentMode.Load().(string); ok && v != "" {
			return v
		}
	}
	return "rule"
}

func (w trayWiring) setRoutingMode(mode string) {
	if w.coord != nil {
		w.coord.SetRoutingMode(mode)
		return
	}
	if w.currentMode != nil {
		w.currentMode.Store(mode)
	}
}

func startTray(ctx context.Context, w trayWiring) *winapp.Tray {
	if w.refreshCh == nil {
		w.refreshCh = make(chan struct{}, 1)
	}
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
	runSync := func() {
		syncTrayStateLoop(ctx, tray, w, w.refreshCh)
	}
	if w.spawnBG != nil {
		w.spawnBG(runSync)
	} else {
		go runSync()
	}
	return tray
}

func notifyTrayRefresh(ch chan struct{}) {
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func buildTrayConfig(ctx context.Context, w trayWiring, updateTooltip func(string)) winapp.TrayConfig {
	return winapp.TrayConfig{
		OnOpenDashboard: func() {
			if w.setWindowVisible != nil {
				w.setWindowVisible(true)
			}
			notifyTrayRefresh(w.refreshCh)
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
			prev := w.routingMode()
			start := time.Now()
			err := mc.PatchMode(mctx, mode)
			result := "ok"
			errMsg := ""
			if err != nil {
				result = "err"
				errMsg = redact.Text(err.Error())
				w.logMgr.Warn("system", fmt.Sprintf("tray switch mode to %s failed: %s", mode, errMsg))
			} else {
				w.setRoutingMode(mode)
				notifyTrayRefresh(w.refreshCh)
				w.logMgr.Info("system", fmt.Sprintf("tray switched mode: %s -> %s", prev, mode))
			}
			if w.st != nil {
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
			}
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
			routeMode := w.routingMode()
			if updateTooltip != nil {
				updateTooltip(fmt.Sprintf("starline — %s (%s) | Mihomo %s", status.Mode, routeMode, status.Version))
			}
			notifyTrayRefresh(w.refreshCh)
			w.logMgr.Info("system", fmt.Sprintf("tray health check: ok (kernel_mode=%s, routing_mode=%s, version=%s)", status.Mode, routeMode, status.Version))
		},
		OnOpenLogs: func() {
			if err := winapp.OpenFolder(w.logDir); err != nil {
				w.logMgr.Warn("system", fmt.Sprintf("open logs folder failed: %v", err))
			}
		},
		OnToggleSysProxy: func() {
			if w.sysProxyMgr == nil {
				w.logMgr.Warn("system", "tray sysproxy toggle ignored: manager not configured")
				return
			}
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
				if nextSt, stErr := w.sysProxyMgr.Status(); stErr == nil && w.coord != nil {
					w.coord.PublishSysProxyState(nextSt)
				} else {
					notifyTrayRefresh(w.refreshCh)
				}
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
			if nextSt, stErr := w.sysProxyMgr.Status(); stErr == nil && w.coord != nil {
				w.coord.PublishSysProxyState(nextSt)
			} else {
				notifyTrayRefresh(w.refreshCh)
			}
		},
		OnResume: func() {
			w.logMgr.Info("system", "system resumed from sleep; triggering recovery")
			if w.coord != nil {
				if ok, detail := w.coord.Recover(ctx, "resume"); !ok && detail != "" {
					w.logMgr.Info("system", fmt.Sprintf("post-resume recovery skipped/failed: %s", detail))
				}
				return
			}
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if status, err := w.kernelMgr.Status(rctx); err == nil {
				w.logMgr.Info("system", fmt.Sprintf("post-resume kernel state=%s connected=%v", status.State, status.Connected))
			}
			notifyTrayRefresh(w.refreshCh)
		},
		OnShutdown: func() {
			w.logMgr.Info("system", "WM_ENDSESSION received; restoring system proxy and shutting down")
			w.stop()
			if w.runExitCleanup != nil {
				w.runExitCleanup(3 * time.Second)
				return
			}
			if w.safeDisableSysProxy != nil {
				w.safeDisableSysProxy()
			}
			if w.kernelMgr.Capabilities().ManageLifecycle {
				sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = w.kernelMgr.Stop(sctx)
				cancel()
			}
		},
		OnQuit: func() {
			w.logMgr.Info("system", "tray quit requested")
			w.stop()
		},
		CurrentMode: func() string {
			return w.routingMode()
		},
		SysProxyEnabled: func() bool {
			if w.sysProxyMgr == nil {
				return false
			}
			stProxy, err := w.sysProxyMgr.Status()
			return err == nil && stProxy.Enabled && stProxy.Dirty
		},
	}
}

func trayPollInterval(visible bool) time.Duration {
	if visible {
		return trayPollVisibleInterval
	}
	return trayPollHiddenInterval
}

func syncTrayState(ctx context.Context, tray *winapp.Tray, w trayWiring) {
	syncTrayStateLoop(ctx, tray, w, nil)
}

func syncTrayStateLoop(ctx context.Context, tray *winapp.Tray, w trayWiring, refreshCh <-chan struct{}) {
	if tray == nil || w.kernelMgr == nil {
		return
	}
	var lastTip string
	var lastConnected bool
	var initialized bool

	isVisible := func() bool {
		if w.windowVisible == nil {
			return true
		}
		return w.windowVisible()
	}

	apply := func(force bool) {
		visible := isVisible()
		// Avoid redundant Status RPC spam while the kernel is stopped and window is hidden.
		if !force && initialized && !visible && !lastConnected && w.kernelMgr.Client() == nil {
			return
		}
		sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		st, err := w.kernelMgr.Status(sctx)
		cancel()

		initialized = true
		lastConnected = err == nil && st.Connected

		nextState := winapp.TrayStateOffline
		nextTip := "Starline — 内核未启动"
		if err != nil {
			nextState = winapp.TrayStateWarn
			nextTip = "Starline — 状态异常"
		} else if st.Connected {
			nextState = winapp.TrayStateOnline
			mode := w.routingMode()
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

	apply(true)
	timer := time.NewTimer(trayPollInterval(isVisible()))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-refreshCh:
			apply(true)
		case <-timer.C:
			apply(false)
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(trayPollInterval(isVisible()))
	}
}
