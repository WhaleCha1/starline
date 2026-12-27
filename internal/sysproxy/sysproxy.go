package sysproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBypass is the default safe proxy bypass list covering loopback,
// RFC1918 private networks, and intranet hostnames.
const DefaultBypass = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>"

// StateFileName is the filename persisted under RunDir for crash recovery.
const StateFileName = "sysproxy-state.json"

// ErrUnsupported is returned on platforms where system proxy control is unavailable.
var ErrUnsupported = errors.New("system proxy is not supported on this platform")

// ErrExternallyModified is returned when re-Enable is attempted while dirty=true
// but current OS proxy settings no longer match the snapshot Starline last applied.
var ErrExternallyModified = errors.New("system proxy was modified externally; refusing to overwrite")

// ProxySettings holds the OS system proxy configuration snapshot.
type ProxySettings struct {
	Enabled       bool   `json:"enabled"`
	Server        string `json:"server"`
	Bypass        string `json:"bypass"`
	AutoConfigURL string `json:"auto_config_url,omitempty"`
}

// RegistryBackend abstracts OS proxy storage and change notification so unit
// tests can run completely in memory without mutating host registry settings.
type RegistryBackend interface {
	Supported() bool
	Read() (ProxySettings, error)
	Write(settings ProxySettings) error
	Notify() error
}

// Status reports current system proxy state and crash-recovery metadata.
type Status struct {
	Enabled       bool   `json:"enabled"`
	Server        string `json:"server"`
	Bypass        string `json:"bypass"`
	AutoConfigURL string `json:"auto_config_url,omitempty"`
	Dirty         bool   `json:"dirty"`
	Owned         bool   `json:"owned,omitempty"`
	RecoveredAt   string `json:"recovered_at,omitempty"`
	Supported     bool   `json:"supported"`
}

type stateSnapshot struct {
	Dirty       bool          `json:"dirty"`
	Original    ProxySettings `json:"original"`
	Applied     ProxySettings `json:"applied,omitempty"`
	UpdatedAt   string        `json:"updated_at,omitempty"`
	RecoveredAt string        `json:"recovered_at,omitempty"`
}

// Manager coordinates three-layer crash-safe system proxy management:
//  1. Before Enable modifies OS settings, persist the original snapshot and dirty=true atomically.
//  2. Disable restores the exact original snapshot and clears dirty (idempotent if clean).
//  3. RecoverIfDirty automatically restores the original snapshot on startup if dirty=true.
type Manager struct {
	mu      sync.Mutex
	runDir  string
	backend RegistryBackend
	now     func() time.Time
}

// NewManager creates a Manager storing recovery state under runDir.
// If backend is nil, DefaultBackend() is used.
func NewManager(runDir string, backend RegistryBackend) *Manager {
	if backend == nil {
		backend = DefaultBackend()
	}
	return &Manager{
		runDir:  strings.TrimSpace(runDir),
		backend: backend,
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// StatePath returns the full path to sysproxy-state.json.
func (m *Manager) StatePath() string {
	if m.runDir == "" {
		return StateFileName
	}
	return filepath.Join(m.runDir, StateFileName)
}

// Status returns the combined OS system proxy settings and recovery state.
func (m *Manager) Status() (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	supported := m.backend.Supported()
	st := Status{
		Supported: supported,
	}

	snap, exists, err := m.readState()
	if err != nil {
		return st, err
	}
	if exists {
		st.Dirty = snap.Dirty
		st.RecoveredAt = snap.RecoveredAt
	}

	if supported {
		cur, err := m.backend.Read()
		if err != nil {
			return st, fmt.Errorf("read system proxy: %w", err)
		}
		st.Enabled = cur.Enabled
		st.Server = cur.Server
		st.Bypass = cur.Bypass
		st.AutoConfigURL = cur.AutoConfigURL
		if exists && snap.Dirty {
			st.Owned = !hasAppliedSignature(snap.Applied) || settingsMatchApplied(cur, snap.Applied)
		}
	}

	return st, nil
}

// Enable snapshots the current OS settings (unless already dirty), writes
// dirty=true atomically to sysproxy-state.json, applies the new proxy settings,
// and notifies the OS to refresh connections.
func (m *Manager) Enable(server, bypass string) error {
	return m.enable(server, bypass, false, false)
}

// EnableIfAvailable rechecks ownership at the snapshot boundary. A port sync
// must never reacquire the system proxy after a concurrent release.
func (m *Manager) EnableIfAvailable(server, bypass string, requireOwned bool) error {
	return m.enable(server, bypass, true, requireOwned)
}

func (m *Manager) enable(server, bypass string, guarded, requireOwned bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.backend.Supported() {
		return ErrUnsupported
	}

	normServer, err := normalizeServer(server)
	if err != nil {
		return err
	}
	normBypass := strings.TrimSpace(bypass)
	if normBypass == "" {
		normBypass = DefaultBypass
	}

	snap, exists, err := m.readState()
	if err != nil {
		return err
	}

	// Preserve the pre-existing original snapshot when re-enabling while dirty
	// (e.g., switching mixed-port), but refuse to overwrite external OS/PAC changes.
	original := snap.Original
	if !exists || !snap.Dirty {
		if requireOwned {
			return ErrExternallyModified
		}
		original, err = m.backend.Read()
		if err != nil {
			return fmt.Errorf("snapshot original system proxy: %w", err)
		}
		if guarded && (original.Enabled || strings.TrimSpace(original.AutoConfigURL) != "") {
			return ErrExternallyModified
		}
	} else if hasAppliedSignature(snap.Applied) {
		cur, err := m.backend.Read()
		if err != nil {
			return fmt.Errorf("read current system proxy: %w", err)
		}
		if !settingsMatchApplied(cur, snap.Applied) {
			return ErrExternallyModified
		}
	} else if guarded {
		return ErrExternallyModified
	}

	applied := ProxySettings{
		Enabled:       true,
		Server:        normServer,
		Bypass:        normBypass,
		AutoConfigURL: "",
	}
	newSnap := stateSnapshot{
		Dirty:       true,
		Original:    original,
		Applied:     applied,
		UpdatedAt:   m.now().UTC().Format(time.RFC3339),
		RecoveredAt: snap.RecoveredAt,
	}

	// Layer 1: Persist snapshot + dirty=true atomically BEFORE mutating OS state.
	if err := m.writeStateAtomic(newSnap); err != nil {
		return fmt.Errorf("persist sysproxy state: %w", err)
	}

	if err := m.backend.Write(applied); err != nil {
		writeErr := fmt.Errorf("write system proxy: %w", err)
		// A failed port change can leave the previous Starline proxy in place.
		// Restore its recovery signature only if the backend still reports it.
		// A partial write may already have installed the new endpoint.
		if snap.Dirty && hasAppliedSignature(snap.Applied) && !settingsMatchApplied(applied, snap.Applied) {
			cur, readErr := m.backend.Read()
			if readErr != nil {
				return errors.Join(writeErr, fmt.Errorf("verify system proxy after failed write: %w", readErr))
			}
			if settingsMatchApplied(cur, snap.Applied) {
				if restoreErr := m.writeStateAtomic(snap); restoreErr != nil {
					return errors.Join(writeErr, fmt.Errorf("restore previous sysproxy state: %w", restoreErr))
				}
			}
		}
		return writeErr
	}
	if err := m.backend.Notify(); err != nil {
		return fmt.Errorf("notify system proxy change: %w", err)
	}
	return nil
}

// Disable precisely restores the original OS settings recorded before Enable
// and clears the dirty flag. Calling Disable when already clean is a no-op.
// If the OS proxy has been modified externally since Enable applied it,
// Disable leaves the external settings untouched and clears dirty.
func (m *Manager) Disable() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.backend.Supported() {
		return ErrUnsupported
	}

	snap, exists, err := m.readState()
	if err != nil {
		return err
	}
	if !exists || !snap.Dirty {
		return nil
	}

	if hasAppliedSignature(snap.Applied) {
		cur, err := m.backend.Read()
		if err != nil {
			return fmt.Errorf("read current system proxy: %w", err)
		}
		if !settingsMatchApplied(cur, snap.Applied) {
			log.Print("sysproxy: system proxy modified externally; skipping restore and clearing dirty state")
			cleaned := stateSnapshot{
				Dirty:       false,
				Original:    snap.Original,
				UpdatedAt:   m.now().UTC().Format(time.RFC3339),
				RecoveredAt: snap.RecoveredAt,
			}
			if err := m.writeStateAtomic(cleaned); err != nil {
				return fmt.Errorf("clear sysproxy dirty state: %w", err)
			}
			return nil
		}
	}

	if err := m.backend.Write(snap.Original); err != nil {
		return fmt.Errorf("restore original system proxy: %w", err)
	}
	notifyErr := m.backend.Notify()

	cleaned := stateSnapshot{
		Dirty:       false,
		Original:    snap.Original,
		UpdatedAt:   m.now().UTC().Format(time.RFC3339),
		RecoveredAt: snap.RecoveredAt,
	}
	if err := m.writeStateAtomic(cleaned); err != nil {
		stateErr := fmt.Errorf("clear sysproxy dirty state: %w", err)
		if notifyErr != nil {
			return errors.Join(fmt.Errorf("notify system proxy restore: %w", notifyErr), stateErr)
		}
		return stateErr
	}
	if notifyErr != nil {
		return fmt.Errorf("notify system proxy restore: %w", notifyErr)
	}
	return nil
}

// RecoverIfDirty checks sysproxy-state.json on startup. If dirty=true (e.g.,
// after a crash or forced kill), it automatically restores the saved original
// settings, clears dirty, records RecoveredAt, and returns (true, nil).
// If the OS proxy has been modified externally since Enable applied it,
// RecoverIfDirty leaves the external settings untouched, clears dirty, and
// returns (false, nil).
func (m *Manager) RecoverIfDirty() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap, exists, err := m.readState()
	if err != nil {
		return false, err
	}
	if !exists || !snap.Dirty {
		return false, nil
	}
	if !m.backend.Supported() {
		return false, ErrUnsupported
	}

	if hasAppliedSignature(snap.Applied) {
		cur, err := m.backend.Read()
		if err != nil {
			return false, fmt.Errorf("read current system proxy: %w", err)
		}
		if !settingsMatchApplied(cur, snap.Applied) {
			log.Print("sysproxy: system proxy modified externally during recovery; skipping restore and clearing dirty state")
			cleaned := stateSnapshot{
				Dirty:       false,
				Original:    snap.Original,
				UpdatedAt:   m.now().UTC().Format(time.RFC3339),
				RecoveredAt: snap.RecoveredAt,
			}
			if err := m.writeStateAtomic(cleaned); err != nil {
				return false, fmt.Errorf("clear sysproxy dirty state: %w", err)
			}
			return false, nil
		}
	}

	if err := m.backend.Write(snap.Original); err != nil {
		return false, fmt.Errorf("recover original system proxy: %w", err)
	}
	notifyErr := m.backend.Notify()

	ts := m.now().UTC().Format(time.RFC3339)
	cleaned := stateSnapshot{
		Dirty:       false,
		Original:    snap.Original,
		UpdatedAt:   ts,
		RecoveredAt: ts,
	}
	if err := m.writeStateAtomic(cleaned); err != nil {
		stateErr := fmt.Errorf("persist recovered sysproxy state: %w", err)
		if notifyErr != nil {
			return true, errors.Join(fmt.Errorf("notify system proxy recovery: %w", notifyErr), stateErr)
		}
		return true, stateErr
	}
	if notifyErr != nil {
		return true, fmt.Errorf("notify system proxy recovery: %w", notifyErr)
	}
	return true, nil
}

func hasAppliedSignature(s ProxySettings) bool {
	return s.Enabled || strings.TrimSpace(s.Server) != "" || strings.TrimSpace(s.AutoConfigURL) != ""
}

func settingsMatchApplied(cur, applied ProxySettings) bool {
	if cur.Enabled != applied.Enabled {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(cur.Server), strings.TrimSpace(applied.Server)) {
		return false
	}
	if strings.TrimSpace(cur.AutoConfigURL) != strings.TrimSpace(applied.AutoConfigURL) {
		return false
	}
	return true
}

func normalizeServer(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("proxy server address is empty")
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("proxy server address contains invalid control characters")
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "http://"):
		s = s[len("http://"):]
	case strings.HasPrefix(lower, "https://"):
		s = s[len("https://"):]
	}
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if s == "" {
		return "", errors.New("proxy server address is empty")
	}
	if strings.ContainsAny(s, ";= \t/@?#") {
		return "", errors.New("proxy server address must be a single host:port endpoint")
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", fmt.Errorf("invalid proxy server address %q: must be host:port", s)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", errors.New("proxy server host is empty")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid proxy server port %q: must be 1..65535", portStr)
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func (m *Manager) readState() (stateSnapshot, bool, error) {
	path := m.StatePath()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return stateSnapshot{}, false, nil
		}
		return stateSnapshot{}, false, fmt.Errorf("read sysproxy state file: %w", err)
	}
	var snap stateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		quarantinePath := fmt.Sprintf("%s.corrupt-%d", path, m.now().UTC().Unix())
		if renErr := renameWithRetry(path, quarantinePath); renErr != nil {
			return stateSnapshot{}, false, fmt.Errorf("parse sysproxy state file: %w (quarantine rename to %s failed: %v)", err, quarantinePath, renErr)
		}
		log.Printf("sysproxy: quarantined corrupt state file %s to %s: %v", path, quarantinePath, err)
		return stateSnapshot{}, false, nil
	}
	return snap, true, nil
}

// renameBackoffs sleeps 200ms total across 5 rename attempts to ride out brief Windows AV locks.
var renameBackoffs = []time.Duration{
	15 * time.Millisecond,
	30 * time.Millisecond,
	60 * time.Millisecond,
	95 * time.Millisecond,
}

func renameWithRetry(oldPath, newPath string) error {
	return renameWithRetryImpl(os.Rename, time.Sleep, isTransientRenameErr, oldPath, newPath)
}

func renameWithRetryImpl(
	renameFn func(string, string) error,
	sleepFn func(time.Duration),
	retryable func(error) bool,
	oldPath, newPath string,
) error {
	var err error
	for attempt := 0; attempt <= len(renameBackoffs); attempt++ {
		err = renameFn(oldPath, newPath)
		if err == nil || attempt == len(renameBackoffs) || !retryable(err) {
			return err
		}
		sleepFn(renameBackoffs[attempt])
	}
	return err
}

func (m *Manager) writeStateAtomic(snap stateSnapshot) error {
	path := m.StatePath()
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create run dir: %w", err)
		}
	}

	payload, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal sysproxy state: %w", err)
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, ".sysproxy-state.*")
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp state file: %w", err)
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp state file: %w", err)
	}

	if err := renameWithRetry(tmpPath, path); err != nil {
		return fmt.Errorf("rename state file: %w", err)
	}
	cleanup = false
	return nil
}
