package kernel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"starline/internal/mihomo"
	"starline/internal/redact"
)

const (
	DefaultMixedPort      = 7897
	DefaultControllerPort = 9097
	DefaultMaxRestarts    = 5
	DefaultReadyTimeout   = 5 * time.Second
	maxStderrCaptureBytes = 4096
)

// DefaultBackoff defines the progressive delay before automatic kernel restarts.
var DefaultBackoff = []time.Duration{
	1 * time.Second,
	3 * time.Second,
	10 * time.Second,
	30 * time.Second,
}

// ErrKernelNotFound is returned when no Mihomo binary is found at configured or local core paths.
var ErrKernelNotFound = errors.New("mihomo kernel binary not found")

// randRead is replaceable in unit tests to verify fail-closed CSPRNG secret generation.
var randRead = rand.Read

// ManagedOptions configures a locally supervised Mihomo kernel process.
type ManagedOptions struct {
	ExePath        string          // Explicit mihomo binary path (never scans Clash Verge dirs)
	DataDir        string          // Base Starline data directory (<DataDir>/core/mihomo.exe)
	WorkDir        string          // Mihomo working directory (-d); defaults to <DataDir>/core
	ConfigDir      string          // Directory for active.yaml & last_good.yaml; defaults to <DataDir>/config or WorkDir
	MixedPort      int             // Local HTTP/SOCKS mixed-port; defaults to PreferredPort or 7897
	PreferredPort  int             // Preferred local mixed-port; defaults to MixedPort or 7897
	PortStrategy   string          // PortStrategyAutoFallback ("auto_fallback", default) or PortStrategyStrict ("strict")
	ControllerPort int             // Preferred controller port on 127.0.0.1; dynamically allocated on conflict
	MaxRestarts    int             // Consecutive abnormal exits before entering degraded; defaults to 5
	Backoff        []time.Duration // Backoff schedule; defaults to [1s, 3s, 10s, 30s]
	ReadyTimeout   time.Duration   // Health probe timeout after start/reload; defaults to 5s
	StableDuration time.Duration   // Continuous healthy uptime before resetting RestartCount (default 60s)
	GOMEMLIMIT     string          // Optional GOMEMLIMIT passed to child Mihomo env when non-empty and unset in env
	GOGC           string          // Optional GOGC passed to child Mihomo env when non-empty and unset in env
	Logger         func(level, msg string)
	OnStateChange  func(state string)
}

// ResolveExePath resolves the Mihomo binary strictly from explicit ExePath,
// <DataDir>/core/mihomo(.exe), or <exeDir>/core/mihomo(.exe).
// It never scans Clash Verge directories or PATH.
func ResolveExePath(explicit, dataDir string) string {
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		if isRegularFile(explicit) {
			return explicit
		}
		return ""
	}
	names := []string{"mihomo.exe", "mihomo"}
	if runtime.GOOS != "windows" {
		names = []string{"mihomo", "mihomo.exe"}
	}
	dirs := make([]string, 0, 2)
	if d := strings.TrimSpace(dataDir); d != "" {
		dirs = append(dirs, filepath.Join(d, "core"))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "core"))
	}
	for _, dir := range dirs {
		for _, name := range names {
			cand := filepath.Join(dir, name)
			if isRegularFile(cand) {
				return cand
			}
		}
	}
	return ""
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// ManagedMihomoAdapter supervises a local Mihomo kernel process with Job Object cleanup,
// dynamic controller port + CSPRNG secret, mixed-port conflict detection, syntax preflight,
// backoff restart with circuit breaker, and atomic config reload with automatic rollback.
type ManagedMihomoAdapter struct {
	opts ManagedOptions

	opMu sync.Mutex // serializes Start/Stop/Reload/Rollback/SwitchMixedPort

	mu               sync.RWMutex
	state            string
	mixedPort        int
	preferredPort    int
	portStrategy     string
	portAutoShifted  bool
	controllerPort   int
	secret           string // strictly in-memory; never logged or exposed via API
	baseURL          string
	client           *mihomo.Client
	activeConfigPath string
	lastGoodPath     string
	restartCount     int
	lastError        string
	lastVersion      string
	lastMeta         bool

	gen           uint64
	stopRequested bool
	stopCh        chan struct{}
	doneCh        chan struct{}
	cmd           *exec.Cmd
	job           *jobObject
	pendingWait   *procExit
}

// NewManagedMihomoAdapter creates a ManagedMihomoAdapter initialized in the stopped state.
// A missing kernel binary does not cause construction to fail; Start returns ErrKernelNotFound.
func NewManagedMihomoAdapter(opts ManagedOptions) *ManagedMihomoAdapter {
	switch {
	case opts.PreferredPort > 0 && opts.MixedPort <= 0:
		opts.MixedPort = opts.PreferredPort
	case opts.MixedPort > 0 && opts.PreferredPort <= 0:
		opts.PreferredPort = opts.MixedPort
	case opts.MixedPort <= 0 && opts.PreferredPort <= 0:
		opts.MixedPort = DefaultMixedPort
		opts.PreferredPort = DefaultMixedPort
	}
	opts.PortStrategy = NormalizePortStrategy(opts.PortStrategy)
	if opts.ControllerPort <= 0 {
		opts.ControllerPort = DefaultControllerPort
	}
	if opts.MaxRestarts <= 0 {
		opts.MaxRestarts = DefaultMaxRestarts
	}
	if len(opts.Backoff) == 0 {
		opts.Backoff = append([]time.Duration(nil), DefaultBackoff...)
	} else {
		opts.Backoff = append([]time.Duration(nil), opts.Backoff...)
	}
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = DefaultReadyTimeout
	}
	if opts.StableDuration <= 0 {
		opts.StableDuration = 60 * time.Second
	}
	if opts.WorkDir == "" && opts.DataDir != "" {
		opts.WorkDir = filepath.Join(opts.DataDir, "core")
	}
	if opts.ConfigDir == "" {
		if opts.DataDir != "" {
			opts.ConfigDir = filepath.Join(opts.DataDir, "config")
		} else {
			opts.ConfigDir = opts.WorkDir
		}
	}

	var activePath, lastGoodPath string
	if opts.ConfigDir != "" {
		activePath = filepath.Join(opts.ConfigDir, "active.yaml")
		lastGoodPath = filepath.Join(opts.ConfigDir, "last_good.yaml")
	}

	return &ManagedMihomoAdapter{
		opts:             opts,
		state:            StateStopped,
		mixedPort:        opts.MixedPort,
		preferredPort:    opts.PreferredPort,
		portStrategy:     opts.PortStrategy,
		activeConfigPath: activePath,
		lastGoodPath:     lastGoodPath,
	}
}

func (a *ManagedMihomoAdapter) Mode() string {
	return "managed"
}

func (a *ManagedMihomoAdapter) ProxyURL() string {
	a.mu.RLock()
	p := a.mixedPort
	a.mu.RUnlock()
	if p <= 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", p)
}

// MixedPort returns the currently active or configured mixed-port.
func (a *ManagedMihomoAdapter) MixedPort() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.mixedPort
}

// SetPortPolicy updates the port conflict strategy and preferred mixed-port.
// While stopped, mixedPort tracks preferredPort immediately; while running,
// portAutoShifted reflects whether the active port differs from preferredPort.
func (a *ManagedMihomoAdapter) SetPortPolicy(strategy string, preferredPort int) {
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
func (a *ManagedMihomoAdapter) PortPolicy() (strategy string, preferredPort int, autoShifted bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.portStrategy, a.preferredPort, a.portAutoShifted
}

// PID returns the currently supervised kernel process ID, or 0 if not running.
func (a *ManagedMihomoAdapter) PID() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.cmd != nil && a.cmd.Process != nil {
		return a.cmd.Process.Pid
	}
	return 0
}

func (a *ManagedMihomoAdapter) ActiveConfigPath() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.activeConfigPath
}

func (a *ManagedMihomoAdapter) LastGoodPath() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.lastGoodPath
}

func (a *ManagedMihomoAdapter) Capabilities() Capabilities {
	return Capabilities{
		ManageLifecycle: true,
		ManageTUN:       false,
		ReloadConfig:    true,
	}
}

func (a *ManagedMihomoAdapter) Client() *mihomo.Client {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.client
}

func (a *ManagedMihomoAdapter) Status(ctx context.Context) (Status, error) {
	a.mu.RLock()
	st := Status{
		Mode:             "managed",
		State:            a.state,
		URL:              a.baseURL,
		MixedPort:        a.mixedPort,
		PreferredPort:    a.preferredPort,
		PortStrategy:     a.portStrategy,
		PortAutoShifted:  a.portAutoShifted,
		RestartCount:     a.restartCount,
		LastError:        a.lastError,
		ActiveConfigPath: a.activeConfigPath,
		LastGoodPath:     a.lastGoodPath,
		Version:          a.lastVersion,
		Meta:             a.lastMeta,
	}
	c := a.client
	secret := a.secret
	a.mu.RUnlock()

	if c != nil && (st.State == StateRunning || st.State == StateStarting) {
		v, err := c.Version(ctx)
		if err != nil {
			sanitized := sanitizeKernelText(err.Error(), secret)
			st.Connected = false
			st.Error = sanitized
			if st.LastError == "" {
				st.LastError = sanitized
			}
			return st, err
		}
		st.Connected = true
		st.Version = v.Version
		st.Meta = v.Meta
		return st, nil
	}

	if st.LastError != "" && st.State == StateDegraded {
		st.Error = st.LastError
	}
	return st, nil
}

// Start launches the managed Mihomo kernel process using ActiveConfigPath.
// Under PortStrategyStrict it fails with ErrPortInUse when the target port is busy.
// Under PortStrategyAutoFallback (default) it probes up to MaxPortFallbackAttempts
// consecutive loopback ports above the target port, updates mixed-port and
// active.yaml before spawning, and marks PortAutoShifted=true.
func (a *ManagedMihomoAdapter) Start(ctx context.Context) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	if a.state == StateRunning || a.state == StateStarting {
		a.mu.RUnlock()
		return nil
	}
	activePath := a.activeConfigPath
	a.mu.RUnlock()

	exePath := ResolveExePath(a.opts.ExePath, a.opts.DataDir)
	if exePath == "" {
		err := ErrKernelNotFound
		a.setLastError(err.Error(), "")
		return err
	}
	if activePath == "" || !isRegularFile(activePath) {
		err := errors.New("no active config file; activate a profile first")
		a.setLastError(err.Error(), "")
		return err
	}
	if err := os.MkdirAll(a.opts.WorkDir, 0o700); err != nil {
		return fmt.Errorf("create work dir: %w", err)
	}
	if err := os.MkdirAll(a.opts.ConfigDir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	a.mu.Lock()
	prevMixedPort := a.mixedPort
	prevShifted := a.portAutoShifted
	a.restartCount = 0
	a.lastError = ""
	a.stopRequested = false
	a.gen++
	gen := a.gen
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	a.stopCh = stopCh
	a.doneCh = doneCh
	a.mu.Unlock()

	a.setState(StateStarting)

	if err := a.launchOnce(ctx, gen, exePath, activePath); err != nil {
		a.mu.Lock()
		a.mixedPort = prevMixedPort
		a.portAutoShifted = prevShifted
		a.stopRequested = true
		close(doneCh)
		a.stopCh = nil
		a.doneCh = nil
		a.mu.Unlock()
		a.setState(StateStopped)
		return err
	}

	go a.watchLoop(gen, stopCh, doneCh, exePath, activePath)
	return nil
}

// Stop terminates the managed Mihomo kernel and waits for the supervision loop to exit.
func (a *ManagedMihomoAdapter) Stop(ctx context.Context) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.Lock()
	stopCh := a.stopCh
	doneCh := a.doneCh
	cmd := a.cmd
	job := a.job
	a.stopRequested = true
	a.gen++
	a.stopCh = nil
	a.doneCh = nil
	a.cmd = nil
	a.job = nil
	a.client = nil
	a.secret = ""
	a.baseURL = ""
	a.controllerPort = 0
	a.restartCount = 0
	a.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if job != nil {
		_ = job.close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-ctx.Done():
			a.setState(StateStopped)
			return ctx.Err()
		}
	}
	a.setState(StateStopped)
	return nil
}

// Reload is an alias for ReloadConfig.
func (a *ManagedMihomoAdapter) Reload(ctx context.Context, configPath string) error {
	return a.ReloadConfig(ctx, configPath)
}

// ReloadConfig validates configPath via `<exe> -t`, backs up last_good.yaml, atomically replaces
// active.yaml, calls PUT /configs?force=true when running, probes GET /version within ReadyTimeout,
// and automatically restores & reloads last_good.yaml on any failure.
func (a *ManagedMihomoAdapter) ReloadConfig(ctx context.Context, configPath string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	src := strings.TrimSpace(configPath)
	if src == "" {
		return errors.New("config path cannot be empty")
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}

	a.mu.RLock()
	running := a.state == StateRunning
	client := a.client
	secret := a.secret
	ctrlPort := a.controllerPort
	mixedPort := a.mixedPort
	activePath := a.activeConfigPath
	lastGoodPath := a.lastGoodPath
	a.mu.RUnlock()

	if activePath == "" {
		return errors.New("managed adapter has no ConfigDir/DataDir configured")
	}
	if err := os.MkdirAll(filepath.Dir(activePath), 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	if a.opts.WorkDir != "" {
		if err := os.MkdirAll(a.opts.WorkDir, 0o700); err != nil {
			return fmt.Errorf("create work dir: %w", err)
		}
	}

	// Patch runtime-managed fields while preserving the rest of the YAML document.
	patched, err := prepareActiveConfigYAML(raw, ctrlPort, mixedPort, secret)
	if err != nil {
		sanitized := sanitizeKernelText(err.Error(), secret)
		a.setLastError(sanitized, secret)
		return errors.New(sanitized)
	}

	// Write candidate to a temp file in ConfigDir for preflight verification.
	tmpCandidate, err := writeTempFile(filepath.Dir(activePath), ".candidate-*.yaml", patched)
	if err != nil {
		return fmt.Errorf("write candidate config: %w", err)
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpCandidate)
		}
	}()

	exePath := ResolveExePath(a.opts.ExePath, a.opts.DataDir)
	if exePath != "" {
		if err := a.preflight(ctx, exePath, tmpCandidate, secret); err != nil {
			a.setLastError(err.Error(), secret)
			return err
		}
	} else if running {
		return ErrKernelNotFound
	}

	hadPrevious := isRegularFile(activePath)
	if hadPrevious && lastGoodPath != "" {
		if prevBytes, readErr := os.ReadFile(activePath); readErr == nil {
			if err := atomicWriteFile(lastGoodPath, prevBytes, 0o600); err != nil {
				return fmt.Errorf("backup last_good.yaml: %w", err)
			}
		}
	}

	if err := os.Rename(tmpCandidate, activePath); err != nil {
		return fmt.Errorf("atomic replace active.yaml: %w", err)
	}
	cleanupTmp = false

	if !running || client == nil {
		a.setLastError("", secret)
		return nil
	}

	reloadErr := client.ReloadConfig(ctx, activePath)
	var probeErr error
	if reloadErr == nil {
		_, probeErr = a.waitReady(ctx, client, a.opts.ReadyTimeout, secret)
	}
	if reloadErr == nil && probeErr == nil {
		a.setLastError("", secret)
		return nil
	}

	cause := reloadErr
	if cause == nil {
		cause = probeErr
	}
	causeMsg := sanitizeKernelText(cause.Error(), secret)

	if hadPrevious && isRegularFile(lastGoodPath) {
		rbCtx, cancel := context.WithTimeout(context.Background(), a.opts.ReadyTimeout+5*time.Second)
		defer cancel()
		if rbErr := a.restoreAndReloadLocked(rbCtx, client, activePath, lastGoodPath, secret); rbErr != nil {
			fullMsg := fmt.Sprintf("reload failed (%s); rollback failed (%s)", causeMsg, sanitizeKernelText(rbErr.Error(), secret))
			a.setLastError(fullMsg, secret)
			return errors.New(fullMsg)
		}
		fullMsg := fmt.Sprintf("reload failed (%s); rolled back to last_good.yaml", causeMsg)
		a.setLastError(fullMsg, secret)
		return errors.New(fullMsg)
	}

	fullMsg := fmt.Sprintf("reload failed (%s)", causeMsg)
	a.setLastError(fullMsg, secret)
	return errors.New(fullMsg)
}

// Rollback restores last_good.yaml into active.yaml and reloads the running kernel if active.
func (a *ManagedMihomoAdapter) Rollback(ctx context.Context) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	running := a.state == StateRunning
	client := a.client
	secret := a.secret
	activePath := a.activeConfigPath
	lastGoodPath := a.lastGoodPath
	a.mu.RUnlock()

	if lastGoodPath == "" || !isRegularFile(lastGoodPath) {
		return errors.New("no last_good.yaml backup available")
	}
	if exePath := ResolveExePath(a.opts.ExePath, a.opts.DataDir); exePath != "" {
		if err := a.preflight(ctx, exePath, lastGoodPath, secret); err != nil {
			a.setLastError(err.Error(), secret)
			return fmt.Errorf("last_good.yaml preflight failed: %w", err)
		}
	}

	if err := a.restoreAndReloadLocked(ctx, func() *mihomo.Client {
		if running {
			return client
		}
		return nil
	}(), activePath, lastGoodPath, secret); err != nil {
		sanitized := sanitizeKernelText(err.Error(), secret)
		a.setLastError(sanitized, secret)
		return errors.New(sanitized)
	}
	a.setLastError("", secret)
	return nil
}

// SwitchMixedPort changes mixed-port explicitly after verifying the target port is free.
// It returns ErrPortInUse if the requested port is already bound.
func (a *ManagedMihomoAdapter) SwitchMixedPort(ctx context.Context, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid mixed-port: %d (must be 1..65535)", port)
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	oldPort := a.mixedPort
	running := a.state == StateRunning
	client := a.client
	secret := a.secret
	ctrlPort := a.controllerPort
	activePath := a.activeConfigPath
	lastGoodPath := a.lastGoodPath
	a.mu.RUnlock()

	if port == oldPort {
		return nil
	}
	if err := checkTCPPortAvailable(port); err != nil {
		return ErrPortInUse{Port: port}
	}

	if running && client != nil {
		if err := client.PatchMixedPort(ctx, port); err != nil {
			return errors.New(sanitizeKernelText(err.Error(), secret))
		}
	}

	if activePath != "" && isRegularFile(activePath) {
		prevBytes, err := os.ReadFile(activePath)
		if err != nil {
			if running && client != nil {
				_ = client.PatchMixedPort(context.Background(), oldPort)
			}
			return fmt.Errorf("read active.yaml: %w", err)
		}
		patched, err := prepareActiveConfigYAML(prevBytes, ctrlPort, port, secret)
		if err != nil {
			if running && client != nil {
				_ = client.PatchMixedPort(context.Background(), oldPort)
			}
			return fmt.Errorf("patch active.yaml mixed-port: %w", err)
		}
		if lastGoodPath != "" {
			_ = atomicWriteFile(lastGoodPath, prevBytes, 0o600)
		}
		if err := atomicWriteFile(activePath, patched, 0o600); err != nil {
			if running && client != nil {
				_ = client.PatchMixedPort(context.Background(), oldPort)
			}
			return fmt.Errorf("write active.yaml: %w", err)
		}
	}

	a.mu.Lock()
	a.mixedPort = port
	a.portAutoShifted = port != a.preferredPort
	a.mu.Unlock()
	a.logf("info", "switched mixed-port from %d to %d", oldPort, port)
	return nil
}

// SetTUN is disabled in P2-A (ManageTUN is false).
func (a *ManagedMihomoAdapter) SetTUN(context.Context, bool) error {
	return ErrUnsupported
}

func (a *ManagedMihomoAdapter) launchOnce(ctx context.Context, gen uint64, exePath, activePath string) error {
	// 1. Resolve mixed-port according to port strategy (strict vs auto_fallback).
	a.mu.RLock()
	preferred := a.preferredPort
	currentMixed := a.mixedPort
	strategy := a.portStrategy
	wasShifted := a.portAutoShifted
	a.mu.RUnlock()

	basePort := preferred
	if !wasShifted && currentMixed > 0 && currentMixed != preferred {
		basePort = currentMixed
	}
	mixedPort, autoShifted, err := selectMixedPort(basePort, preferred, strategy, checkTCPPortAvailable)
	if err != nil {
		a.setLastError(err.Error(), "")
		return err
	}
	if autoShifted && mixedPort != basePort {
		a.logf("info", "preferred port %d busy, auto-shifted mixed-port to %d", basePort, mixedPort)
	}
	a.mu.Lock()
	if a.gen != gen || a.stopRequested || ctx.Err() != nil {
		a.mu.Unlock()
		return errors.New("start cancelled")
	}
	a.mixedPort = mixedPort
	a.portAutoShifted = autoShifted
	a.mu.Unlock()

	// 2. Allocate controller port (preferred port, or dynamic 127.0.0.1:0 on conflict).
	ctrlPort, err := allocateControllerPort(a.opts.ControllerPort)
	if err != nil {
		return fmt.Errorf("allocate controller port: %w", err)
	}

	// 3. Generate a fresh 32-byte CSPRNG secret (fail-closed).
	secret, err := generateControllerSecret()
	if err != nil {
		return fmt.Errorf("generate controller secret: %w", err)
	}

	// 4. Patch active.yaml atomically with controller port, secret, and mixed-port.
	if a.isGenCancelled(ctx, gen) {
		return errors.New("start cancelled")
	}
	raw, err := os.ReadFile(activePath)
	if err != nil {
		return fmt.Errorf("read active.yaml: %w", err)
	}
	patched, err := prepareActiveConfigYAML(raw, ctrlPort, mixedPort, secret)
	if err != nil {
		return fmt.Errorf("prepare active.yaml: %w", err)
	}
	if a.isGenCancelled(ctx, gen) {
		return errors.New("start cancelled")
	}
	if err := atomicWriteFile(activePath, patched, 0o600); err != nil {
		return fmt.Errorf("write active.yaml: %w", err)
	}

	// 5. Preflight syntax check: <exe> -t -d <WorkDir> -f <active.yaml>.
	if a.isGenCancelled(ctx, gen) {
		return errors.New("start cancelled")
	}
	if err := a.preflight(ctx, exePath, activePath, secret); err != nil {
		if a.isGenCancelled(ctx, gen) {
			return errors.New("start cancelled")
		}
		a.setLastErrorIfGen(gen, err.Error(), secret)
		return err
	}

	// 6. Create Job Object (Windows KILL_ON_JOB_CLOSE).
	if a.isGenCancelled(ctx, gen) {
		return errors.New("start cancelled")
	}
	job, err := newJobObject()
	if err != nil {
		return err
	}

	// 7. Spawn Mihomo process hidden (no console flash on Windows).
	args := []string{"-d", a.opts.WorkDir, "-f", activePath}
	cmd := exec.Command(exePath, args...)
	cmd.Dir = a.opts.WorkDir
	if env := buildChildEnv(os.Environ(), a.opts.GOMEMLIMIT, a.opts.GOGC); env != nil {
		cmd.Env = env
	}
	configureHiddenProc(cmd)
	stderrBuf := newCappedBuffer(maxStderrCaptureBytes)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = job.close()
		msg := sanitizeKernelText(fmt.Sprintf("start mihomo failed: %s", err.Error()), secret)
		a.setLastErrorIfGen(gen, msg, secret)
		return errors.New(msg)
	}

	if err := job.attach(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = job.close()
		return fmt.Errorf("bind process to job object: %w", err)
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", ctrlPort)
	client := mihomo.NewClient(baseURL, secret)

	a.mu.Lock()
	if a.gen != gen || a.stopRequested || ctx.Err() != nil {
		a.mu.Unlock()
		_ = job.close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return errors.New("start cancelled")
	}
	a.controllerPort = ctrlPort
	a.secret = secret
	a.baseURL = baseURL
	a.client = client
	a.cmd = cmd
	a.job = job
	a.mu.Unlock()

	a.logf("info", "spawned mihomo pid=%d controller=127.0.0.1:%d mixed-port=%d", cmd.Process.Pid, ctrlPort, mixedPort)

	// 8. Probe GET /version within ReadyTimeout (default 5s).
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	readyCtx, cancel := context.WithTimeout(ctx, a.opts.ReadyTimeout)
	defer cancel()

	ver, probeErr := waitReadyWithExit(readyCtx, client, waitDone, secret)
	if probeErr != nil {
		_ = job.close()
		_ = cmd.Process.Kill()
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
		}
		a.mu.Lock()
		if a.cmd == cmd {
			a.cmd = nil
			a.job = nil
		}
		cancelled := a.gen != gen || a.stopRequested || ctx.Err() != nil
		a.mu.Unlock()
		if cancelled {
			return errors.New("start cancelled")
		}
		detail := sanitizeKernelText(probeErr.Error(), secret)
		if stderrTail := sanitizeKernelText(stderrBuf.String(), secret); stderrTail != "" {
			detail = fmt.Sprintf("%s: %s", detail, stderrTail)
		}
		a.setLastErrorIfGen(gen, detail, secret)
		return errors.New(detail)
	}

	a.mu.Lock()
	if a.gen != gen || a.stopRequested || ctx.Err() != nil {
		cmdToKill := a.cmd
		jobToClose := a.job
		if a.cmd == cmd {
			a.cmd = nil
			a.job = nil
			a.client = nil
			a.secret = ""
			a.baseURL = ""
		}
		a.mu.Unlock()
		if jobToClose != nil {
			_ = jobToClose.close()
		}
		if cmdToKill != nil && cmdToKill.Process != nil {
			_ = cmdToKill.Process.Kill()
		}
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
		}
		return errors.New("start cancelled")
	}
	a.lastVersion = ver.Version
	a.lastMeta = ver.Meta
	a.lastError = ""
	changed := a.state != StateRunning
	a.state = StateRunning
	cb := a.opts.OnStateChange
	a.pendingWait = &procExit{cmd: cmd, waitDone: waitDone, stderr: stderrBuf, secret: secret, startedAt: time.Now()}
	a.mu.Unlock()
	if changed && cb != nil {
		cb(StateRunning)
	}
	return nil
}

type procExit struct {
	cmd       *exec.Cmd
	waitDone  chan error
	stderr    *cappedBuffer
	secret    string
	startedAt time.Time
}

func (a *ManagedMihomoAdapter) watchLoop(gen uint64, stopCh, doneCh chan struct{}, exePath, activePath string) {
	defer close(doneCh)

	loopCtx, loopCancel := context.WithCancel(context.Background())
	defer loopCancel()
	stopWatcherDone := make(chan struct{})
	defer close(stopWatcherDone)
	go func() {
		select {
		case <-stopCh:
			loopCancel()
		case <-stopWatcherDone:
		}
	}()

	for {
		a.mu.Lock()
		if a.gen != gen || a.stopRequested {
			a.mu.Unlock()
			return
		}
		pe := a.pendingWait
		a.pendingWait = nil
		a.mu.Unlock()

		if pe == nil {
			return
		}

		// Wait for process exit or intentional stop.
		var exitErr error
		select {
		case <-stopCh:
			return
		case exitErr = <-pe.waitDone:
		}

		a.mu.Lock()
		if a.gen != gen || a.stopRequested {
			a.mu.Unlock()
			return
		}
		jobToClose := a.job
		a.job = nil
		a.cmd = nil
		a.client = nil
		uptime := time.Since(pe.startedAt)
		if uptime >= a.opts.StableDuration {
			a.restartCount = 0
		}
		a.restartCount++
		count := a.restartCount
		msg := "mihomo exited unexpectedly"
		if exitErr != nil {
			msg = fmt.Sprintf("mihomo exited: %s", exitErr.Error())
		}
		if tail := pe.stderr.String(); tail != "" {
			msg = fmt.Sprintf("%s: %s", msg, tail)
		}
		sanitized := sanitizeKernelText(msg, pe.secret)
		a.lastError = sanitized
		maxRestarts := a.opts.MaxRestarts
		backoffList := a.opts.Backoff
		a.mu.Unlock()

		if jobToClose != nil {
			_ = jobToClose.close()
		}

		a.logf("warn", "%s (restart_count=%d/%d)", sanitized, count, maxRestarts)

		if count >= maxRestarts {
			a.setStateIfGen(gen, StateDegraded)
			return
		}

		a.setStateIfGen(gen, StateStarting)

		// Loop backoff + relaunch until either healthy, degraded, or stopped.
		for {
			idx := count - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(backoffList) {
				idx = len(backoffList) - 1
			}
			delay := backoffList[idx]
			timer := time.NewTimer(delay)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}

			if a.isGenCancelled(loopCtx, gen) {
				return
			}

			err := a.launchOnce(loopCtx, gen, exePath, activePath)
			if err == nil {
				break
			}

			a.mu.Lock()
			if a.gen != gen || a.stopRequested || loopCtx.Err() != nil {
				a.mu.Unlock()
				return
			}
			a.restartCount++
			count = a.restartCount
			a.lastError = sanitizeKernelText(err.Error(), a.secret)
			a.mu.Unlock()

			a.logf("warn", "restart attempt failed: %s (restart_count=%d/%d)", err.Error(), count, maxRestarts)
			if count >= maxRestarts {
				a.setStateIfGen(gen, StateDegraded)
				return
			}
		}
	}
}

func (a *ManagedMihomoAdapter) preflight(ctx context.Context, exePath, cfgPath, secret string) error {
	args := []string{"-t", "-d", a.opts.WorkDir, "-f", cfgPath}
	cmd := exec.CommandContext(ctx, exePath, args...)
	cmd.Dir = a.opts.WorkDir
	configureHiddenProc(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := sanitizeKernelText(strings.TrimSpace(string(out)), secret)
		if msg == "" {
			msg = sanitizeKernelText(err.Error(), secret)
		}
		return fmt.Errorf("mihomo config preflight failed: %s", msg)
	}
	return nil
}

func (a *ManagedMihomoAdapter) restoreAndReloadLocked(ctx context.Context, client *mihomo.Client, activePath, lastGoodPath, secret string) error {
	goodBytes, err := os.ReadFile(lastGoodPath)
	if err != nil {
		return fmt.Errorf("read last_good.yaml: %w", err)
	}
	if err := atomicWriteFile(activePath, goodBytes, 0o600); err != nil {
		return fmt.Errorf("restore active.yaml: %w", err)
	}
	if client == nil {
		return nil
	}
	if err := client.ReloadConfig(ctx, activePath); err != nil {
		return err
	}
	_, err = a.waitReady(ctx, client, a.opts.ReadyTimeout, secret)
	return err
}

func (a *ManagedMihomoAdapter) waitReady(ctx context.Context, client *mihomo.Client, timeout time.Duration, secret string) (mihomo.VersionResponse, error) {
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return waitReadyWithExit(probeCtx, client, nil, secret)
}

func waitReadyWithExit(ctx context.Context, client *mihomo.Client, waitDone <-chan error, secret string) (mihomo.VersionResponse, error) {
	var lastErr error
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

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
				return mihomo.VersionResponse{}, fmt.Errorf("process exited before becoming ready: %s", sanitizeKernelText(exitErr.Error(), secret))
			}
			return mihomo.VersionResponse{}, errors.New("process exited before becoming ready")
		case <-ctx.Done():
			if lastErr != nil {
				return mihomo.VersionResponse{}, fmt.Errorf("health probe timed out: %s", sanitizeKernelText(lastErr.Error(), secret))
			}
			return mihomo.VersionResponse{}, fmt.Errorf("health probe timed out: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (a *ManagedMihomoAdapter) isGenCancelled(ctx context.Context, gen uint64) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	a.mu.RLock()
	cancelled := a.gen != gen || a.stopRequested
	a.mu.RUnlock()
	return cancelled
}

func (a *ManagedMihomoAdapter) setState(state string) {
	a.mu.Lock()
	changed := a.state != state
	a.state = state
	cb := a.opts.OnStateChange
	a.mu.Unlock()
	if changed && cb != nil {
		cb(state)
	}
}

func (a *ManagedMihomoAdapter) setStateIfGen(gen uint64, state string) {
	a.mu.Lock()
	if a.gen != gen || a.stopRequested {
		a.mu.Unlock()
		return
	}
	changed := a.state != state
	a.state = state
	cb := a.opts.OnStateChange
	a.mu.Unlock()
	if changed && cb != nil {
		cb(state)
	}
}

func (a *ManagedMihomoAdapter) setLastError(msg, secret string) {
	clean := sanitizeKernelText(msg, secret)
	a.mu.Lock()
	a.lastError = clean
	a.mu.Unlock()
}

func (a *ManagedMihomoAdapter) setLastErrorIfGen(gen uint64, msg, secret string) {
	clean := sanitizeKernelText(msg, secret)
	a.mu.Lock()
	if a.gen == gen && !a.stopRequested {
		a.lastError = clean
	}
	a.mu.Unlock()
}

func buildChildEnv(base []string, goMemLimit, goGC string) []string {
	goMemLimit = strings.TrimSpace(goMemLimit)
	goGC = strings.TrimSpace(goGC)
	if goMemLimit == "" && goGC == "" {
		return nil
	}
	caseInsensitive := runtime.GOOS == "windows"
	addMemLimit := goMemLimit != "" && !hasEnvKey(base, "GOMEMLIMIT", caseInsensitive)
	addGC := goGC != "" && !hasEnvKey(base, "GOGC", caseInsensitive)
	if !addMemLimit && !addGC {
		return nil
	}
	out := make([]string, len(base), len(base)+2)
	copy(out, base)
	if addMemLimit {
		out = append(out, "GOMEMLIMIT="+goMemLimit)
	}
	if addGC {
		out = append(out, "GOGC="+goGC)
	}
	return out
}

func hasEnvKey(env []string, key string, caseInsensitive bool) bool {
	prefix := key + "="
	for _, entry := range env {
		if len(entry) < len(prefix) {
			continue
		}
		if caseInsensitive {
			if strings.EqualFold(entry[:len(prefix)], prefix) {
				return true
			}
		} else if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

func (a *ManagedMihomoAdapter) logf(level, format string, args ...any) {
	if a.opts.Logger == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	a.mu.RLock()
	secret := a.secret
	a.mu.RUnlock()
	a.opts.Logger(level, sanitizeKernelText(msg, secret))
}

func generateControllerSecret() (string, error) {
	var buf [32]byte
	n, err := randRead(buf[:])
	if err != nil || n != len(buf) {
		if err == nil {
			err = errors.New("short CSPRNG read")
		}
		return "", fmt.Errorf("CSPRNG failure: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func checkTCPPortAvailable(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	return ln.Close()
}

// selectMixedPort chooses a free loopback port starting at basePort.
// Under PortStrategyStrict it returns ErrPortInUse{Port: basePort} if busy.
// Under PortStrategyAutoFallback it probes up to MaxPortFallbackAttempts consecutive
// ports above basePort before returning ErrPortInUse{Port: basePort}.
func selectMixedPort(basePort, preferredPort int, strategy string, probe func(int) error) (port int, autoShifted bool, err error) {
	if basePort <= 0 || basePort > 65535 {
		basePort = DefaultMixedPort
	}
	if probe == nil {
		probe = checkTCPPortAvailable
	}
	if probe(basePort) == nil {
		return basePort, preferredPort > 0 && basePort != preferredPort, nil
	}
	if NormalizePortStrategy(strategy) == PortStrategyStrict {
		return 0, false, ErrPortInUse{Port: basePort}
	}
	for i := 1; i <= MaxPortFallbackAttempts; i++ {
		cand := basePort + i
		if cand > 65535 {
			break
		}
		if probe(cand) == nil {
			return cand, true, nil
		}
	}
	return 0, false, ErrPortInUse{Port: basePort}
}

func allocateControllerPort(preferred int) (int, error) {
	if preferred > 0 && preferred <= 65535 {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
			_ = ln.Close()
			return preferred, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	addr := ln.Addr().(*net.TCPAddr)
	port := addr.Port
	_ = ln.Close()
	return port, nil
}

func prepareActiveConfigYAML(raw []byte, ctrlPort, mixedPort int, secret string) ([]byte, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(raw)) == 0 {
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode},
			},
		}
	} else {
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse YAML: %w", err)
		}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode},
			},
		}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("config root must be a YAML mapping")
	}

	if ctrlPort > 0 {
		setMappingScalar(root, "external-controller", "!!str", fmt.Sprintf("127.0.0.1:%d", ctrlPort))
	}
	if secret != "" {
		setMappingScalar(root, "secret", "!!str", secret)
	}
	if mixedPort > 0 {
		setMappingScalar(root, "mixed-port", "!!int", strconv.Itoa(mixedPort))
	}
	// Safety guardrail for P2-A (ManageTUN is false): clamp any enabled tun block to false.
	if tunNode := findMappingValue(root, "tun"); tunNode != nil && tunNode.Kind == yaml.MappingNode {
		if en := findMappingValue(tunNode, "enable"); en != nil && strings.EqualFold(en.Value, "true") {
			en.Tag = "!!bool"
			en.Value = "false"
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("encode YAML: %w", err)
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func findMappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setMappingScalar(m *yaml.Node, key, tag, value string) {
	if existing := findMappingValue(m, key); existing != nil {
		existing.Kind = yaml.ScalarNode
		existing.Tag = tag
		existing.Value = value
		existing.Style = 0
		return
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value},
	)
}

func writeTempFile(dir, pattern string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	tmpPath := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Chmod(0o600); err != nil {
		// On Windows Chmod may be limited, ignore non-fatal errors after write.
		_ = err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

func atomicWriteFile(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := writeTempFile(dir, ".tmp-*", data)
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		_ = err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sanitizeKernelText(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
	}
	if s == "" {
		return ""
	}
	return redact.SanitizeLogLine(s)
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newCappedBuffer(max int) *cappedBuffer {
	return &cappedBuffer{max: max}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = b.buf[len(b.buf)-b.max:]
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}
