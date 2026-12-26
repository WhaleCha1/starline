// Package apply provides the single serialized configuration transaction pipeline
// (compile -> stage -> reload/preflight -> commit -> rollback) shared by GUI, CLI,
// scheduler, and automation entry points.
package apply

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/redact"
)

const rollbackTimeout = 5 * time.Second

// Result summarizes the outcome of a staged kernel config apply.
type Result struct {
	Reloaded         bool   `json:"reloaded"`
	ActiveConfigPath string `json:"active_config_path,omitempty"`
	ReloadError      string `json:"reload_error,omitempty"`
}

// StagedRequest describes a single serialized config apply transaction.
type StagedRequest struct {
	ProfileID string
	YAML      []byte
	ConfigDir string
	Kernel    kernel.Manager
	// Commit runs after a successful kernel reload (or when reload is unsupported).
	// Returning an error causes Coordinator to attempt a best-effort rollback.
	Commit func(ctx context.Context) error
	// Rollback runs if Commit fails after the kernel has already reloaded.
	// When nil and Kernel supports Rollback, Kernel.Rollback is invoked automatically.
	Rollback func(ctx context.Context) error
	// OnApplied runs after both kernel reload and Commit succeed.
	OnApplied func(ctx context.Context, res Result)
}

// Coordinator serializes all config mutations and kernel reloads under a single mutex
// so GUI, CLI, scheduler, and recovery flows cannot race on active.yaml or DB state.
type Coordinator struct {
	mu  sync.Mutex
	bus *events.Bus
}

// NewCoordinator constructs a Coordinator optionally publishing config_reloaded events to bus.
func NewCoordinator(bus *events.Bus) *Coordinator {
	return &Coordinator{bus: bus}
}

// SetEventBus attaches or replaces the event bus used for config_reloaded notifications.
func (c *Coordinator) SetEventBus(bus *events.Bus) {
	c.mu.Lock()
	c.bus = bus
	c.mu.Unlock()
}

// Lock acquires the coordinator's global configuration mutex for multi-step read-modify-write flows.
func (c *Coordinator) Lock() { c.mu.Lock() }

// Unlock releases the coordinator's global configuration mutex.
func (c *Coordinator) Unlock() { c.mu.Unlock() }

// WithLock executes fn while holding the global configuration mutex.
func (c *Coordinator) WithLock(fn func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return fn()
}

// ApplyYAMLLocked writes YAML bytes to a restricted temp file (0o600 + fsync),
// reloads the kernel, executes Commit, and attempts automatic rollback if Commit fails.
// Callers must hold the Coordinator lock (e.g. via WithLock or Lock/Unlock).
func (c *Coordinator) ApplyYAMLLocked(ctx context.Context, req StagedRequest) (Result, error) {
	var res Result
	canReload := req.Kernel != nil && req.Kernel.Capabilities().ReloadConfig

	if canReload {
		tmpPath, err := WriteTempYAML(req.ConfigDir, ".compile-*.yaml", req.YAML)
		if err != nil {
			return res, err
		}
		defer func() { _ = os.Remove(tmpPath) }()

		if err := req.Kernel.ReloadConfig(ctx, tmpPath); err != nil {
			res.ReloadError = redact.Text(err.Error())
			c.emitReload(req.ProfileID, false, res.ReloadError, "")
			return res, err
		}
		res.Reloaded = true
		res.ActiveConfigPath = req.Kernel.ActiveConfigPath()
	} else if req.Kernel != nil {
		res.ReloadError = "current kernel adapter does not support config reload"
	}

	if req.Commit != nil {
		if err := req.Commit(ctx); err != nil {
			var rbErr error
			if res.Reloaded || req.Rollback != nil {
				baseCtx := ctx
				if baseCtx == nil {
					baseCtx = context.Background()
				}
				rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(baseCtx), rollbackTimeout)
				if req.Rollback != nil {
					rbErr = req.Rollback(rbCtx)
				} else if req.Kernel != nil && req.Kernel.LastGoodPath() != "" {
					rbErr = req.Kernel.Rollback(rbCtx)
				}
				rbCancel()
			}
			rbMsg := ""
			if rbErr != nil {
				rbMsg = redact.Text(rbErr.Error())
				res.ReloadError = fmt.Sprintf("rollback failed: %s", rbMsg)
			}
			c.emitReload(req.ProfileID, false, redact.Text(err.Error()), rbMsg)
			if rbErr != nil {
				return res, fmt.Errorf("%w (rollback failed: %w)", err, rbErr)
			}
			return res, err
		}
	}

	if req.OnApplied != nil {
		req.OnApplied(ctx, res)
	}
	c.emitReload(req.ProfileID, res.Reloaded, res.ReloadError, "")
	return res, nil
}

// ApplyYAML acquires the Coordinator lock and runs ApplyYAMLLocked.
func (c *Coordinator) ApplyYAML(ctx context.Context, req StagedRequest) (Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ApplyYAMLLocked(ctx, req)
}

func (c *Coordinator) emitReload(profileID string, reloaded bool, errMsg, rollbackErrMsg string) {
	if c.bus == nil {
		return
	}
	payload := map[string]any{
		"profile_id": profileID,
		"reloaded":   reloaded,
	}
	if errMsg != "" {
		payload["error"] = errMsg
	}
	if rollbackErrMsg != "" {
		payload["rollback_error"] = rollbackErrMsg
		payload["rollback_failed"] = true
	}
	c.bus.Publish(events.TypeConfigReloaded, payload)
}

// WriteTempYAML creates a 0o600 fsynced temporary YAML file inside dir and returns its path.
func WriteTempYAML(dir, pattern string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create config dir: %w", err)
	}
	tmpFile, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("create temp compiled yaml: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return "", fmt.Errorf("write temp compiled yaml: %w", err)
	}
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return "", err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return "", fmt.Errorf("sync temp compiled yaml: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		cleanup()
		return "", err
	}
	return tmpPath, nil
}
