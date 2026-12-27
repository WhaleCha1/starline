package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"starline/internal/mihomo"
	"starline/internal/redact"
	"starline/internal/svcpipc"
	"starline/internal/svcproto"
)

const (
	// ServiceName is the Windows SCM service identifier.
	ServiceName = "StarlineService"

	defaultMixedPort    = 7897
	defaultReadyTimeout = 5 * time.Second

	unverifiedTUNError = "TUN rollback could not be verified; TUN may still be active"
	maxAutoRestarts    = 3
	restartWindow      = 60 * time.Second
)

// Build-time injectable version metadata via:
// -ldflags "-X main.ServiceVersion=... -X main.ServiceBuildID=..."
var (
	ServiceVersion = "0.2.2"
	ServiceBuildID = ""
)

// KernelUpgrader delegates signed kernel upgrades to an updater implementation
// without coupling starline-svc directly to a concrete updater package.
type KernelUpgrader interface {
	Upgrade(ctx context.Context, version string) (svcproto.UpgradeKernelResult, error)
}

// UWPExempter toggles CheckNetIsolation loopback exemption for UWP packages.
type UWPExempter interface {
	SetExempt(ctx context.Context, packageFamily string, enable bool) (svcproto.UWPExemptResult, error)
}

// KernelProcess represents a supervised kernel process bound to a Job Object.
type KernelProcess interface {
	PID() int
	Version() (string, bool)
	Reload(ctx context.Context, cfgPath string) error
	Stop(ctx context.Context) error
	Wait() <-chan error
}

// ProcessRunner abstracts local Mihomo preflight and Job-Object process launch.
type ProcessRunner interface {
	Preflight(ctx context.Context, exePath, runDir, cfgPath, secret string) error
	Start(ctx context.Context, exePath, runDir, cfgPath, ctrlURL, secret string) (KernelProcess, error)
}

// HandlerConfig configures the privileged IPC handler.
// Notice: it intentionally has no SQLite, DPAPI, or user-directory fields.
type HandlerConfig struct {
	RunDir         string
	KernelExe      string
	ControllerPort int
	AllowTUN       bool
	Runner         ProcessRunner
	Upgrader       KernelUpgrader
	Exempter       UWPExempter
	RestrictDir    func(dir string) error // Defaults to ensureExclusiveRunDir (SY/BA protected DACL)
	Logger         func(level, msg string)
}

// Handler implements the whitelisted IPC methods for starline-svc.
type Handler struct {
	cfg HandlerConfig

	opMu sync.Mutex

	mu            sync.RWMutex
	proc          KernelProcess
	ctrlClient    *mihomo.Client
	running       bool
	state         string
	ctrlURL       string
	secret        string // ephemeral in-memory credential; NEVER logged
	mixedPort     int
	tunEnabled    bool
	restartTUN    bool // pending crash restart, cancellable by an explicit disable
	tunUnverified bool // expose a release action without authorizing TUN on restart
	kernelVersion string
	meta          bool
	lastError     string
	lastWarnings  []string
	activeCfgPath string
	// lastGoodPath stores a synced snapshot of the last configuration that passed
	// preflight and started/reloaded cleanly
	// for diagnostics and manual recovery; Handler does not auto-restore from it.
	lastGoodPath string
	lastRawYAML  []byte
	watchGen     uint64
	watchCancel  context.CancelFunc
	crashTimes   []time.Time
}

// NewHandler creates a Handler ready to serve IPC requests.
func NewHandler(cfg HandlerConfig) *Handler {
	if cfg.RunDir == "" {
		cfg.RunDir = defaultRunDir()
	}
	if cfg.ControllerPort <= 0 {
		cfg.ControllerPort = svcproto.DefaultControllerPort
	}
	if cfg.Runner == nil {
		cfg.Runner = &execProcessRunner{}
	}
	if cfg.Exempter == nil {
		cfg.Exempter = defaultUWPExempter{}
	}
	if cfg.RestrictDir == nil {
		cfg.RestrictDir = ensureExclusiveRunDir
	}
	return &Handler{
		cfg:           cfg,
		state:         "stopped",
		activeCfgPath: filepath.Join(cfg.RunDir, "active.yaml"),
		lastGoodPath:  filepath.Join(cfg.RunDir, "last_good.yaml"),
	}
}

// Handle dispatches a validated, whitelisted IPC request.
func (h *Handler) Handle(ctx context.Context, req svcproto.Request, _ svcpipc.PeerInfo) svcproto.Response {
	switch req.Method {
	case svcproto.MethodStatus:
		return h.handleStatus(req)
	case svcproto.MethodStart:
		return h.handleStart(ctx, req)
	case svcproto.MethodStop:
		return h.handleStop(ctx, req)
	case svcproto.MethodReload:
		return h.handleReload(ctx, req)
	case svcproto.MethodSetTUN:
		return h.handleSetTUN(ctx, req)
	case svcproto.MethodUpgradeKernel:
		return h.handleUpgradeKernel(ctx, req)
	case svcproto.MethodUWPExempt:
		return h.handleUWPExempt(ctx, req)
	default:
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeUnauthorizedMethod, "unauthorized ipc method")
	}
}

// Shutdown stops any running child kernel process cleanly.
func (h *Handler) Shutdown(ctx context.Context) error {
	h.opMu.Lock()
	defer h.opMu.Unlock()
	return h.stopLocked(ctx)
}

func (h *Handler) capabilities() []string {
	all := svcproto.AllowedMethods()
	if h.cfg.Upgrader != nil {
		return all
	}
	out := make([]string, 0, len(all))
	for _, m := range all {
		if m == svcproto.MethodUpgradeKernel {
			continue
		}
		out = append(out, m)
	}
	return out
}

func (h *Handler) handleStatus(req svcproto.Request) svcproto.Response {
	st := h.statusSnapshot()
	st.ProtocolVersion = svcproto.ProtocolVersion
	st.Capabilities = h.capabilities()
	resp, err := svcproto.NewOKResponse(req.ID, st)
	if err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	return resp
}

func (h *Handler) handleStart(ctx context.Context, req svcproto.Request) svcproto.Response {
	var p svcproto.StartParams
	if err := svcproto.DecodeStrict(req.Params, &p); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
	}

	h.opMu.Lock()
	defer h.opMu.Unlock()

	if h.cfg.KernelExe == "" {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeUnavailable, "kernel binary path is not configured")
	}

	// A conservative "possibly active" status must not become a new request
	// for takeover on a controlled restart. Require a verified toggle first.
	h.mu.RLock()
	uncertain := h.tunUnverified
	h.mu.RUnlock()
	if uncertain || p.EnableTUN == nil {
		off := false
		p.EnableTUN = &off
	}
	raw := p.YAML
	if len(raw) == 0 {
		h.mu.RLock()
		raw = append([]byte(nil), h.lastRawYAML...)
		h.mu.RUnlock()
	}
	if len(raw) == 0 {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, "yaml configuration payload is required")
	}

	if err := h.cfg.RestrictDir(h.cfg.RunDir); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, fmt.Sprintf("prepare run dir: %v", err))
	}

	mixedPort := p.MixedPort
	if mixedPort <= 0 {
		mixedPort = defaultMixedPort
	}
	ctrlPort, err := allocateLoopbackPort(h.cfg.ControllerPort)
	if err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodePortInUse, err.Error())
	}

	sanitized, secret, warnings, err := svcproto.SanitizeYAMLWithSecret(raw, svcproto.SanitizeOptions{
		RunDir:         h.cfg.RunDir,
		ControllerPort: ctrlPort,
		MixedPort:      mixedPort,
		AllowTUN:       h.cfg.AllowTUN,
		ForceTUN:       p.EnableTUN,
	})
	if err != nil {
		h.logf("warn", "start rejected during sanitize: %v", err)
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeSanitizeRejected, err.Error())
	}

	// Write candidate config atomically inside the exclusive RunDir.
	candPath := filepath.Join(h.cfg.RunDir, "candidate.yaml")
	if err := atomicWriteFile(candPath, sanitized, 0o600); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, sanitizeSecret(err.Error(), secret))
	}
	defer func() { _ = os.Remove(candPath) }()

	// Preflight with local mihomo -t before disrupting any running process.
	if err := h.cfg.Runner.Preflight(ctx, h.cfg.KernelExe, h.cfg.RunDir, candPath, secret); err != nil {
		msg := sanitizeSecret(err.Error(), secret)
		h.setLastError(msg)
		h.logf("warn", "start preflight failed: %s", msg)
		return svcproto.NewErrorResponse(req.ID, svcproto.CodePreflightFailed, msg)
	}

	// Stop existing kernel cleanly before launching the new instance.
	_ = h.stopLocked(ctx)

	if err := atomicWriteFile(h.activeCfgPath, sanitized, 0o600); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, sanitizeSecret(err.Error(), secret))
	}

	ctrlURL := fmt.Sprintf("http://127.0.0.1:%d", ctrlPort)
	proc, err := h.cfg.Runner.Start(ctx, h.cfg.KernelExe, h.cfg.RunDir, h.activeCfgPath, ctrlURL, secret)
	if err != nil {
		msg := sanitizeSecret(err.Error(), secret)
		h.setLastError(msg)
		h.logf("error", "start kernel failed: %s", msg)
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, msg)
	}

	if err := atomicWriteFile(h.lastGoodPath, sanitized, 0o600); err != nil {
		h.logf("warn", "write last_good.yaml failed: %s", sanitizeSecret(err.Error(), secret))
	}
	ver, meta := proc.Version()
	tunEffective := extractYAMLTunEnabled(sanitized) && h.cfg.AllowTUN
	ctrlClient := resolveControllerClient(proc, ctrlURL, secret)
	watchCtx, watchCancel := context.WithCancel(context.Background())

	h.mu.Lock()
	h.watchGen++
	gen := h.watchGen
	h.watchCancel = watchCancel
	h.proc = proc
	h.ctrlClient = ctrlClient
	h.running = true
	h.state = "running"
	h.ctrlURL = ctrlURL
	h.secret = secret
	h.mixedPort = mixedPort
	h.tunEnabled = tunEffective
	h.tunUnverified = false
	h.kernelVersion = ver
	h.meta = meta
	h.lastError = ""
	h.lastWarnings = warnings
	h.lastRawYAML = append([]byte(nil), raw...)
	h.mu.Unlock()

	go h.watchProc(gen, watchCtx, proc)

	h.logf("info", "kernel started pid=%d ctrl=%s mixed_port=%d tun=%t", proc.PID(), ctrlURL, mixedPort, tunEffective)
	resp, err := svcproto.NewOKResponse(req.ID, h.statusSnapshot())
	if err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	return resp
}

func (h *Handler) handleStop(ctx context.Context, req svcproto.Request) svcproto.Response {
	h.opMu.Lock()
	defer h.opMu.Unlock()

	if err := h.stopLocked(ctx); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	resp, err := svcproto.NewOKResponse(req.ID, h.statusSnapshot())
	if err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	return resp
}

func (h *Handler) handleReload(ctx context.Context, req svcproto.Request) svcproto.Response {
	var p svcproto.ReloadParams
	if err := svcproto.DecodeStrict(req.Params, &p); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
	}
	if len(p.YAML) == 0 {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, "yaml configuration payload is required")
	}

	h.opMu.Lock()
	defer h.opMu.Unlock()

	h.mu.RLock()
	tunCur := h.tunEnabled
	h.mu.RUnlock()

	return h.applyConfigLocked(ctx, req.ID, p.YAML, tunCur, false)
}

func (h *Handler) handleSetTUN(ctx context.Context, req svcproto.Request) svcproto.Response {
	var p svcproto.SetTUNParams
	if err := svcproto.DecodeStrict(req.Params, &p); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
	}

	h.opMu.Lock()
	defer h.opMu.Unlock()

	if p.Enabled && !h.cfg.AllowTUN {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeUnavailable, "TUN mode is disabled by service policy")
	}

	h.mu.Lock()
	if !p.Enabled && !h.running && h.restartTUN {
		h.restartTUN = false
		h.mu.Unlock()
		return h.handleStatus(req)
	}
	raw := h.lastRawYAML
	h.mu.Unlock()
	return h.applyConfigLocked(ctx, req.ID, raw, p.Enabled, true)
}

func verifyTUN(ctx context.Context, client *mihomo.Client, want bool) error {
	actual, err := client.ReadTUN(ctx)
	if err != nil {
		return errors.New("TUN readback failed")
	}
	if actual != want {
		return fmt.Errorf("TUN readback mismatch (want=%t got=%t)", want, actual)
	}
	return ctx.Err()
}

// A lost controller response does not mean the mutation was rejected. If a
// full reload was attempted, restore its DNS and routing changes as well.
func (h *Handler) rollbackTUN(ctx context.Context, proc KernelProcess, client *mihomo.Client, previous bool, reload bool) error {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
	defer cancel()
	var restoreErr error
	if reload {
		reloadCtx, done := context.WithTimeout(rbCtx, 2*time.Second)
		restoreErr = proc.Reload(reloadCtx, h.activeCfgPath)
		done()
	}
	if !reload || restoreErr != nil {
		if err := client.PatchTUN(rbCtx, previous); err != nil {
			h.logf("warn", "TUN rollback patch was not acknowledged")
		}
	}
	actual, err := client.ReadTUN(rbCtx)
	h.mu.Lock()
	if h.running {
		h.tunUnverified = err != nil
		h.tunEnabled = err == nil && actual
	}
	h.mu.Unlock()
	if err != nil {
		return errors.New(unverifiedTUNError)
	}
	if actual != previous {
		return fmt.Errorf("TUN rollback failed (current=%t)", actual)
	}
	if restoreErr != nil {
		return errors.New("TUN restored but previous DNS and routing configuration could not be verified")
	}
	return nil
}

func (h *Handler) applyConfigLocked(ctx context.Context, reqID string, rawYAML []byte, wantTUN, toggle bool) (resp svcproto.Response) {
	h.mu.RLock()
	proc := h.proc
	running := h.running
	ctrlURL := h.ctrlURL
	client := h.ctrlClient
	previous := h.tunEnabled
	secret := h.secret
	mixedPort := h.mixedPort
	h.mu.RUnlock()

	if !running || proc == nil || (toggle && client == nil) {
		return svcproto.NewErrorResponse(reqID, svcproto.CodeNotRunning, "kernel is not running")
	}
	if err := ctx.Err(); err != nil {
		return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, err.Error())
	}

	ctrlPort := extractPort(ctrlURL, h.cfg.ControllerPort)
	sanitized, _, warnings, err := svcproto.SanitizeYAMLWithSecret(rawYAML, svcproto.SanitizeOptions{
		RunDir:         h.cfg.RunDir,
		ControllerPort: ctrlPort,
		MixedPort:      mixedPort,
		Secret:         secret, // preserve live ephemeral secret on hot reload
		AllowTUN:       h.cfg.AllowTUN,
		ForceTUN:       &wantTUN,
	})
	if err != nil {
		msg := sanitizeSecret(err.Error(), secret)
		h.logf("warn", "reload rejected during sanitize: %s", msg)
		return svcproto.NewErrorResponse(reqID, svcproto.CodeSanitizeRejected, msg)
	}

	prevActive, readErr := os.ReadFile(h.activeCfgPath)
	patched, reloaded := false, false
	if toggle {
		if readErr != nil || len(prevActive) == 0 {
			return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, "cannot snapshot current configuration for TUN rollback")
		}
		defer func() {
			if resp.OK || (!patched && !reloaded) {
				return
			}
			if err := h.rollbackTUN(ctx, proc, client, previous, reloaded); err != nil {
				resp.Error += "; " + err.Error()
				h.logf("error", "%s", resp.Error)
			}
			h.setLastError(resp.Error)
		}()
		// Hot-patching only enable is safe if the sanitized target already matches
		// every other setting, including DNS, interception and automatic routing.
		flagOnly, patchErr := patchYAMLTunEnabled(prevActive, wantTUN)
		if patchErr == nil && bytes.Equal(flagOnly, sanitized) {
			patched = true
			err = client.PatchTUN(ctx, wantTUN)
			if err == nil {
				err = verifyTUN(ctx, client, wantTUN)
			}
			if err != nil {
				h.logf("warn", "TUN hot-patch was not confirmed, retrying via full reload")
			}
		}
	}
	hot := patched && err == nil
	if !hot {
		if err := ctx.Err(); err != nil {
			return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, err.Error())
		}
		candPath := filepath.Join(h.cfg.RunDir, "candidate.yaml")
		if err := atomicWriteFile(candPath, sanitized, 0o600); err != nil {
			return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, sanitizeSecret(err.Error(), secret))
		}
		defer func() { _ = os.Remove(candPath) }()
		if err := h.cfg.Runner.Preflight(ctx, h.cfg.KernelExe, h.cfg.RunDir, candPath, secret); err != nil {
			msg := sanitizeSecret(err.Error(), secret)
			h.setLastError(msg)
			h.logf("warn", "reload preflight failed: %s", msg)
			return svcproto.NewErrorResponse(reqID, svcproto.CodePreflightFailed, msg)
		}
	}
	if err := ctx.Err(); err != nil {
		return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, err.Error())
	}
	if err := atomicWriteFile(h.activeCfgPath, sanitized, 0o600); err != nil {
		return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, sanitizeSecret(err.Error(), secret))
	}
	if !hot {
		reloaded = true
		err = proc.Reload(ctx, h.activeCfgPath)
		if err == nil && toggle {
			err = verifyTUN(ctx, client, wantTUN)
		}
		if err != nil {
			msg := sanitizeSecret(err.Error(), secret)
			if readErr == nil && len(prevActive) > 0 {
				if restoreErr := atomicWriteFile(h.activeCfgPath, prevActive, 0o600); restoreErr != nil {
					// Never reload the failed candidate as a rollback.
					reloaded = false
					patched = true
					msg += "; failed to restore active.yaml"
				}
			}
			h.setLastError(msg)
			h.logf("error", "kernel reload failed: %s", msg)
			return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, msg)
		}
	}
	if err := atomicWriteFile(h.lastGoodPath, sanitized, 0o600); err != nil {
		h.logf("warn", "write last_good.yaml failed: %s", sanitizeSecret(err.Error(), secret))
	}

	h.mu.Lock()
	h.lastRawYAML = append([]byte(nil), rawYAML...)
	h.tunEnabled = wantTUN && h.cfg.AllowTUN
	if toggle {
		h.tunUnverified = false
	}
	h.lastWarnings = warnings
	h.lastError = ""
	tunNow := h.tunEnabled
	h.mu.Unlock()

	h.logf("info", "kernel reloaded tun=%t", tunNow)
	resp, err = svcproto.NewOKResponse(reqID, h.statusSnapshot())
	if err != nil {
		return svcproto.NewErrorResponse(reqID, svcproto.CodeInternal, err.Error())
	}
	return resp
}

func (h *Handler) handleUpgradeKernel(ctx context.Context, req svcproto.Request) svcproto.Response {
	var p svcproto.UpgradeKernelParams
	if err := svcproto.DecodeStrict(req.Params, &p); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
	}
	if err := svcproto.ValidateSemver(p.Version); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
	}
	h.opMu.Lock()
	defer h.opMu.Unlock()
	if h.cfg.Upgrader == nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeUnavailable, "kernel upgrader is not configured")
	}
	res, err := h.cfg.Upgrader.Upgrade(ctx, strings.TrimSpace(p.Version))
	if err != nil {
		h.logf("warn", "kernel upgrade version=%s failed: %v", p.Version, err)
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	h.logf("info", "kernel upgraded version=%s applied=%t", res.Version, res.Applied)
	resp, err := svcproto.NewOKResponse(req.ID, res)
	if err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	return resp
}

func (h *Handler) handleUWPExempt(ctx context.Context, req svcproto.Request) svcproto.Response {
	var p svcproto.UWPExemptParams
	if err := svcproto.DecodeStrict(req.Params, &p); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
	}
	if err := svcproto.ValidatePackageFamilyName(p.PackageFamily); err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
	}
	res, err := h.cfg.Exempter.SetExempt(ctx, strings.TrimSpace(p.PackageFamily), p.Enable)
	if err != nil {
		h.logf("warn", "uwp_exempt pfn=%s enable=%t failed: %v", p.PackageFamily, p.Enable, err)
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	h.logf("info", "uwp_exempt pfn=%s enable=%t ok", p.PackageFamily, p.Enable)
	resp, err := svcproto.NewOKResponse(req.ID, res)
	if err != nil {
		return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, err.Error())
	}
	return resp
}

func (h *Handler) stopLocked(ctx context.Context) error {
	h.mu.Lock()
	h.watchGen++
	watchCancel := h.watchCancel
	h.watchCancel = nil
	proc := h.proc
	h.proc = nil
	h.ctrlClient = nil
	h.running = false
	h.state = "stopped"
	h.tunEnabled = false
	h.tunUnverified = false
	h.secret = ""
	h.ctrlURL = ""
	h.crashTimes = nil
	h.restartTUN = false
	h.mu.Unlock()

	if watchCancel != nil {
		watchCancel()
	}
	if proc == nil {
		return nil
	}
	err := proc.Stop(ctx)
	h.logf("info", "kernel stopped pid=%d", proc.PID())
	return err
}

func restartBackoff(attempt int) time.Duration {
	if attempt <= 1 {
		return time.Second
	}
	if attempt == 2 {
		return 2 * time.Second
	}
	return 4 * time.Second
}

func pruneCrashTimes(times []time.Time, now time.Time, window time.Duration) []time.Time {
	cutoff := now.Add(-window)
	out := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			out = append(out, ts)
		}
	}
	return out
}

func (h *Handler) watchProc(gen uint64, watchCtx context.Context, proc KernelProcess) {
	waitCh := proc.Wait()
	if waitCh == nil {
		return
	}
	exitErr := <-waitCh
	h.mu.Lock()
	if h.watchGen != gen {
		h.mu.Unlock()
		return
	}
	secret := h.secret
	raw := append([]byte(nil), h.lastRawYAML...)
	mixedPort := h.mixedPort
	tunWant := h.tunEnabled
	h.proc = nil
	h.ctrlClient = nil
	h.running = false
	h.state = "stopped"
	h.tunEnabled = false
	h.tunUnverified = false
	h.secret = ""
	h.ctrlURL = ""
	if exitErr != nil {
		h.lastError = sanitizeSecret(fmt.Sprintf("kernel exited unexpectedly: %v", exitErr), secret)
	}
	if exitErr == nil || len(raw) == 0 || watchCtx.Err() != nil || h.cfg.KernelExe == "" {
		h.mu.Unlock()
		if exitErr != nil {
			h.logf("warn", "kernel exited unexpectedly pid=%d: %s", proc.PID(), sanitizeSecret(exitErr.Error(), secret))
		}
		return
	}
	now := time.Now()
	h.crashTimes = pruneCrashTimes(h.crashTimes, now, restartWindow)
	if len(h.crashTimes) >= maxAutoRestarts {
		msg := fmt.Sprintf("kernel exited unexpectedly (%s); crash-loop guard stopped restart after %d attempts in %s", sanitizeSecret(exitErr.Error(), secret), maxAutoRestarts, restartWindow)
		h.lastError = msg
		h.mu.Unlock()
		h.logf("error", "%s", msg)
		return
	}
	h.crashTimes = append(h.crashTimes, now)
	attempt := len(h.crashTimes)
	h.restartTUN = tunWant
	h.mu.Unlock()

	delay := restartBackoff(attempt)
	h.logf("warn", "kernel exited unexpectedly pid=%d: %s (auto-restart %d/%d in %s)", proc.PID(), sanitizeSecret(exitErr.Error(), secret), attempt, maxAutoRestarts, delay)

	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-watchCtx.Done():
		return
	}

	h.attemptAutoRestart(gen, watchCtx, raw, mixedPort)
}

func (h *Handler) attemptAutoRestart(gen uint64, watchCtx context.Context, raw []byte, mixedPort int) {
	h.opMu.Lock()
	defer h.opMu.Unlock()

	h.mu.RLock()
	stillValid := h.watchGen == gen && watchCtx.Err() == nil && h.cfg.KernelExe != ""
	tunWant := h.restartTUN
	h.mu.RUnlock()
	if !stillValid {
		return
	}
	// Keep pending takeover visible to recovery until the restart has committed.
	defer func() {
		h.mu.Lock()
		if h.watchGen == gen {
			h.restartTUN = false
		}
		h.mu.Unlock()
	}()

	restartCtx, cancel := context.WithTimeout(watchCtx, 15*time.Second)
	defer cancel()

	if err := h.cfg.RestrictDir(h.cfg.RunDir); err != nil {
		h.setLastError(fmt.Sprintf("auto-restart prepare run dir: %v", err))
		h.logf("error", "auto-restart prepare run dir failed: %v", err)
		return
	}
	if mixedPort <= 0 {
		mixedPort = defaultMixedPort
	}
	ctrlPort, err := allocateLoopbackPort(h.cfg.ControllerPort)
	if err != nil {
		h.setLastError(fmt.Sprintf("auto-restart allocate port: %v", err))
		h.logf("error", "auto-restart allocate port failed: %v", err)
		return
	}
	sanitized, secret, warnings, err := svcproto.SanitizeYAMLWithSecret(raw, svcproto.SanitizeOptions{
		RunDir:         h.cfg.RunDir,
		ControllerPort: ctrlPort,
		MixedPort:      mixedPort,
		AllowTUN:       h.cfg.AllowTUN,
		ForceTUN:       &tunWant,
	})
	if err != nil {
		msg := sanitizeSecret(err.Error(), secret)
		h.setLastError("auto-restart sanitize failed: " + msg)
		h.logf("error", "auto-restart sanitize failed: %s", msg)
		return
	}
	candPath := filepath.Join(h.cfg.RunDir, "candidate.yaml")
	if err := atomicWriteFile(candPath, sanitized, 0o600); err != nil {
		h.setLastError(sanitizeSecret(err.Error(), secret))
		return
	}
	defer func() { _ = os.Remove(candPath) }()

	if err := h.cfg.Runner.Preflight(restartCtx, h.cfg.KernelExe, h.cfg.RunDir, candPath, secret); err != nil {
		msg := sanitizeSecret(err.Error(), secret)
		h.setLastError("auto-restart preflight failed: " + msg)
		h.logf("error", "auto-restart preflight failed: %s", msg)
		return
	}
	if err := atomicWriteFile(h.activeCfgPath, sanitized, 0o600); err != nil {
		h.setLastError(sanitizeSecret(err.Error(), secret))
		return
	}
	ctrlURL := fmt.Sprintf("http://127.0.0.1:%d", ctrlPort)
	proc, err := h.cfg.Runner.Start(restartCtx, h.cfg.KernelExe, h.cfg.RunDir, h.activeCfgPath, ctrlURL, secret)
	if err != nil {
		msg := sanitizeSecret(err.Error(), secret)
		h.setLastError("auto-restart start failed: " + msg)
		h.logf("error", "auto-restart start failed: %s", msg)
		return
	}
	if err := atomicWriteFile(h.lastGoodPath, sanitized, 0o600); err != nil {
		h.logf("warn", "write last_good.yaml failed: %s", sanitizeSecret(err.Error(), secret))
	}

	ver, meta := proc.Version()
	tunEffective := extractYAMLTunEnabled(sanitized) && h.cfg.AllowTUN
	ctrlClient := resolveControllerClient(proc, ctrlURL, secret)
	nextCtx, nextCancel := context.WithCancel(context.Background())

	h.mu.Lock()
	if h.watchGen != gen || watchCtx.Err() != nil {
		h.mu.Unlock()
		nextCancel()
		_ = proc.Stop(context.Background())
		return
	}
	h.watchGen++
	nextGen := h.watchGen
	h.restartTUN = false
	h.watchCancel = nextCancel
	h.proc = proc
	h.ctrlClient = ctrlClient
	h.running = true
	h.state = "running"
	h.ctrlURL = ctrlURL
	h.secret = secret
	h.mixedPort = mixedPort
	h.tunEnabled = tunEffective
	h.tunUnverified = false
	h.kernelVersion = ver
	h.meta = meta
	h.lastError = ""
	h.lastWarnings = warnings
	h.mu.Unlock()

	go h.watchProc(nextGen, nextCtx, proc)
	h.logf("info", "kernel auto-restarted pid=%d ctrl=%s tun=%t", proc.PID(), ctrlURL, tunEffective)
}

func (h *Handler) statusSnapshot() svcproto.StatusResult {
	h.mu.RLock()
	pid := 0
	if h.proc != nil {
		pid = h.proc.PID()
	}
	lastError := h.lastError
	if h.tunUnverified && !strings.Contains(lastError, unverifiedTUNError) {
		if lastError != "" {
			lastError += "; "
		}
		lastError += unverifiedTUNError
	}
	st := svcproto.StatusResult{
		Running:        h.running,
		State:          h.state,
		PID:            pid,
		ControllerURL:  h.ctrlURL,
		Secret:         h.secret,
		MixedPort:      h.mixedPort,
		TUNEnabled:     h.tunEnabled || h.tunUnverified || h.restartTUN,
		KernelVersion:  h.kernelVersion,
		Meta:           h.meta,
		LastError:      lastError,
		ServiceVersion: ServiceVersion,
		Warnings:       append([]string(nil), h.lastWarnings...),
	}
	kernelExe := h.cfg.KernelExe
	h.mu.RUnlock()
	if !st.Running {
		// A permission or transient I/O error cannot establish absence.
		info, err := os.Lstat(kernelExe)
		if kernelExe != "" && err != nil && !errors.Is(err, os.ErrNotExist) {
			return st
		}
		available := err == nil && info.Mode().IsRegular() && info.Size() > 0
		st.CoreAvailable = &available
	} else {
		available := true
		st.CoreAvailable = &available
	}
	return st
}

func (h *Handler) setLastError(msg string) {
	h.mu.Lock()
	h.lastError = msg
	h.mu.Unlock()
}

func (h *Handler) logf(level, format string, args ...any) {
	if h.cfg.Logger == nil {
		return
	}
	h.mu.RLock()
	secret := h.secret
	h.mu.RUnlock()
	msg := sanitizeSecret(fmt.Sprintf(format, args...), secret)
	h.cfg.Logger(level, msg)
}

func resolveControllerClient(proc KernelProcess, ctrlURL, secret string) *mihomo.Client {
	if ep, ok := proc.(*execKernelProcess); ok && ep.client != nil {
		return ep.client
	}
	if strings.TrimSpace(ctrlURL) == "" {
		return nil
	}
	return mihomo.NewClient(ctrlURL, secret)
}

func extractYAMLTunEnabled(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil || doc == nil {
		return false
	}
	for k, v := range doc {
		if !strings.EqualFold(strings.TrimSpace(k), "tun") {
			continue
		}
		tunMap, ok := v.(map[string]any)
		if !ok {
			return false
		}
		for tk, tv := range tunMap {
			if strings.EqualFold(strings.TrimSpace(tk), "enable") {
				b, ok := tv.(bool)
				return ok && b
			}
		}
		return false
	}
	return false
}

func patchYAMLTunEnabled(data []byte, enabled bool) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("YAML root must be a mapping")
	}
	root := doc.Content[0]
	boolVal := strconv.FormatBool(enabled)

	for i := 0; i+1 < len(root.Content); i += 2 {
		if !strings.EqualFold(strings.TrimSpace(root.Content[i].Value), "tun") {
			continue
		}
		tunNode := root.Content[i+1]
		if tunNode.Kind != yaml.MappingNode {
			return nil, errors.New("tun configuration must be a mapping")
		}
		for j := 0; j+1 < len(tunNode.Content); j += 2 {
			if strings.EqualFold(strings.TrimSpace(tunNode.Content[j].Value), "enable") {
				tunNode.Content[j+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: boolVal}
				return yaml.Marshal(&doc)
			}
		}
		tunNode.Content = append(tunNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "enable"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: boolVal},
		)
		return yaml.Marshal(&doc)
	}

	root.Content = append(root.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "tun"},
		&yaml.Node{
			Kind: yaml.MappingNode,
			Tag:  "!!map",
			Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "enable"},
				{Kind: yaml.ScalarNode, Tag: "!!bool", Value: boolVal},
			},
		},
	)
	return yaml.Marshal(&doc)
}

func sanitizeSecret(msg, secret string) string {
	out := msg
	if secret != "" {
		out = strings.ReplaceAll(out, secret, "[REDACTED]")
	}
	return redact.Text(out)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".starline-svc-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := renameWithRetry(tmpName, path, 6, 50*time.Millisecond); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// buildKernelEnv returns nil (inherit parent env verbatim) unless GOMEMLIMIT or GOGC
// is explicitly configured in lookup, in which case only set/non-empty entries are
// forwarded without ever hardcoding a default memory limit.
func buildKernelEnv(base []string, lookup func(string) (string, bool)) []string {
	var overrides []struct{ key, val string }
	for _, key := range []string{"GOMEMLIMIT", "GOGC"} {
		if val, ok := lookup(key); ok {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				overrides = append(overrides, struct{ key, val string }{key: key, val: trimmed})
			}
		}
	}
	if len(overrides) == 0 {
		return nil
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		skip := false
		if ok {
			for _, ov := range overrides {
				if strings.EqualFold(k, ov.key) {
					skip = true
					break
				}
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	for _, ov := range overrides {
		out = append(out, ov.key+"="+ov.val)
	}
	return out
}

func allocateLoopbackPort(preferred int) (int, error) {
	if preferred > 0 && preferred <= 65535 {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
			_ = ln.Close()
			return preferred, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate loopback controller port: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func extractPort(rawURL string, fallback int) int {
	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(rawURL, "http://"), "https://"))
	if err != nil {
		return fallback
	}
	var port int
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil || port <= 0 || port > 65535 {
		return fallback
	}
	return port
}

// execProcessRunner launches the real local Mihomo binary bound to a Windows Job Object.
type execProcessRunner struct{}

func (r *execProcessRunner) Preflight(ctx context.Context, exePath, runDir, cfgPath, secret string) error {
	cmd := exec.CommandContext(ctx, exePath, "-t", "-d", runDir, "-f", cfgPath)
	cmd.Dir = runDir
	configureHiddenProc(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := sanitizeSecret(strings.TrimSpace(string(out)), secret)
		if msg == "" {
			msg = sanitizeSecret(err.Error(), secret)
		}
		return fmt.Errorf("mihomo preflight failed: %s", msg)
	}
	return nil
}

func (r *execProcessRunner) Start(ctx context.Context, exePath, runDir, cfgPath, ctrlURL, secret string) (KernelProcess, error) {
	job, err := newSvcJobObject()
	if err != nil {
		return nil, err
	}
	env := buildKernelEnv(os.Environ(), os.LookupEnv)
	proc, err := startSuspendedKernelProcess(exePath, runDir, []string{"-d", runDir, "-f", cfgPath}, env, job)
	if err != nil {
		_ = job.close()
		return nil, fmt.Errorf("spawn mihomo: %w", err)
	}
	waitDone := proc.Wait()

	client := mihomo.NewClient(ctrlURL, secret)
	readyCtx, cancel := context.WithTimeout(ctx, defaultReadyTimeout)
	defer cancel()

	ver, err := waitReady(readyCtx, client, waitDone, secret)
	if err != nil {
		_ = job.close()
		_ = proc.Kill()
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
		}
		return nil, err
	}

	return &execKernelProcess{
		proc:     proc,
		job:      job,
		client:   client,
		secret:   secret,
		waitDone: waitDone,
		version:  ver.Version,
		meta:     ver.Meta,
	}, nil
}

func waitReady(ctx context.Context, client *mihomo.Client, waitDone <-chan error, secret string) (mihomo.VersionResponse, error) {
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		callCtx, cancel := context.WithTimeout(ctx, time.Second)
		v, err := client.Version(callCtx)
		cancel()
		if err == nil {
			return v, nil
		}
		lastErr = err
		select {
		case exitErr := <-waitDone:
			if exitErr != nil {
				return mihomo.VersionResponse{}, fmt.Errorf("mihomo exited before ready: %s", sanitizeSecret(exitErr.Error(), secret))
			}
			return mihomo.VersionResponse{}, errors.New("mihomo exited before ready")
		case <-ctx.Done():
			return mihomo.VersionResponse{}, fmt.Errorf("mihomo readiness timed out: %s", sanitizeSecret(fmt.Sprint(lastErr), secret))
		case <-ticker.C:
		}
	}
}

type execKernelProcess struct {
	proc     *spawnedProcess
	job      *svcJobObject
	client   *mihomo.Client
	secret   string
	waitDone <-chan error
	version  string
	meta     bool
	stopOnce sync.Once
}

func (p *execKernelProcess) PID() int {
	if p.proc != nil {
		return p.proc.PID()
	}
	return 0
}

func (p *execKernelProcess) Version() (string, bool) {
	return p.version, p.meta
}

func (p *execKernelProcess) Reload(ctx context.Context, cfgPath string) error {
	if err := p.client.ReloadConfig(ctx, cfgPath); err != nil {
		return fmt.Errorf("reload mihomo config: %s", sanitizeSecret(err.Error(), p.secret))
	}
	return nil
}

func (p *execKernelProcess) Stop(ctx context.Context) error {
	var stopErr error
	p.stopOnce.Do(func() {
		if p.job != nil {
			_ = p.job.close()
		}
		if p.proc != nil {
			_ = p.proc.Kill()
		}
		select {
		case <-p.waitDone:
		case <-ctx.Done():
			stopErr = ctx.Err()
		case <-time.After(3 * time.Second):
		}
	})
	return stopErr
}

func (p *execKernelProcess) Wait() <-chan error {
	return p.waitDone
}
