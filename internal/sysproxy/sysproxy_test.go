package sysproxy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mockBackend struct {
	supported        bool
	current          ProxySettings
	readErr          error
	writeErr         error
	afterFailedWrite *ProxySettings
	notifyErr        error

	readCalls   int
	writeCalls  int
	notifyCalls int
	writes      []ProxySettings
}

func newMockBackend(initial ProxySettings) *mockBackend {
	return &mockBackend{
		supported: true,
		current:   initial,
	}
}

func (b *mockBackend) Supported() bool { return b.supported }

func (b *mockBackend) Read() (ProxySettings, error) {
	b.readCalls++
	if b.readErr != nil {
		return ProxySettings{}, b.readErr
	}
	return b.current, nil
}

func (b *mockBackend) Write(s ProxySettings) error {
	b.writeCalls++
	if b.writeErr != nil {
		if b.afterFailedWrite != nil {
			b.current = *b.afterFailedWrite
		}
		return b.writeErr
	}
	b.current = s
	b.writes = append(b.writes, s)
	return nil
}

func (b *mockBackend) Notify() error {
	b.notifyCalls++
	return b.notifyErr
}

func TestDefaultBypassContainsSafeRanges(t *testing.T) {
	for _, token := range []string{"localhost", "127.*", "10.*", "172.16.*", "192.168.*", "<local>"} {
		if !strings.Contains(DefaultBypass, token) {
			t.Errorf("DefaultBypass %q missing %q", DefaultBypass, token)
		}
	}
}

func TestEnableDisableRoundTrip(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{
		Enabled: true,
		Server:  "127.0.0.1:8888",
		Bypass:  "localhost;<local>",
	}
	backend := newMockBackend(orig)
	mgr := NewManager(runDir, backend)
	fixed := time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return fixed }

	if err := mgr.Enable("http://127.0.0.1:7897/", ""); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status after Enable failed: %v", err)
	}
	if !st.Supported || !st.Enabled || !st.Dirty {
		t.Fatalf("unexpected status after Enable: %+v", st)
	}
	if st.Server != "127.0.0.1:7897" {
		t.Fatalf("got server %q, want 127.0.0.1:7897", st.Server)
	}
	if st.Bypass != DefaultBypass {
		t.Fatalf("got bypass %q, want DefaultBypass", st.Bypass)
	}
	if backend.notifyCalls != 1 {
		t.Fatalf("expected 1 Notify call after Enable, got %d", backend.notifyCalls)
	}

	// Verify state file persists original snapshot and dirty=true.
	raw, err := os.ReadFile(mgr.StatePath())
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var snap stateSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("parse state file: %v", err)
	}
	if !snap.Dirty || snap.Original != orig {
		t.Fatalf("unexpected state snapshot: %+v", snap)
	}

	// Disable restores exact original settings and clears dirty.
	if err := mgr.Disable(); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if backend.current != orig {
		t.Fatalf("backend after Disable = %+v, want %+v", backend.current, orig)
	}
	st, err = mgr.Status()
	if err != nil {
		t.Fatalf("Status after Disable failed: %v", err)
	}
	if st.Dirty {
		t.Fatalf("expected dirty=false after Disable, got %+v", st)
	}
	if backend.notifyCalls != 2 {
		t.Fatalf("expected 2 Notify calls after Disable, got %d", backend.notifyCalls)
	}
}

func TestDisableIdempotentWhenClean(t *testing.T) {
	runDir := t.TempDir()
	manual := ProxySettings{Enabled: true, Server: "127.0.0.1:9999", Bypass: "custom"}
	backend := newMockBackend(manual)
	mgr := NewManager(runDir, backend)

	// No state file yet: Disable must be a no-op and never overwrite manual settings.
	if err := mgr.Disable(); err != nil {
		t.Fatalf("first Disable (no state) failed: %v", err)
	}
	if backend.writeCalls != 0 || backend.notifyCalls != 0 {
		t.Fatalf("expected 0 writes/notifies, got writes=%d notifies=%d", backend.writeCalls, backend.notifyCalls)
	}
	if backend.current != manual {
		t.Fatalf("manual settings modified: %+v", backend.current)
	}

	// Enable then Disable twice: second Disable must be a no-op.
	if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	if err := mgr.Disable(); err != nil {
		t.Fatalf("first Disable failed: %v", err)
	}
	writesAfterFirst := backend.writeCalls
	notifiesAfterFirst := backend.notifyCalls

	if err := mgr.Disable(); err != nil {
		t.Fatalf("second Disable failed: %v", err)
	}
	if backend.writeCalls != writesAfterFirst || backend.notifyCalls != notifiesAfterFirst {
		t.Fatalf("second Disable was not idempotent: writes %d->%d notifies %d->%d",
			writesAfterFirst, backend.writeCalls, notifiesAfterFirst, backend.notifyCalls)
	}
}

func TestEnableTwicePreservesOriginalBaseline(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{Enabled: false, Server: "", Bypass: ""}
	backend := newMockBackend(orig)
	mgr := NewManager(runDir, backend)

	if err := mgr.Enable("127.0.0.1:7897", "localhost"); err != nil {
		t.Fatalf("first Enable failed: %v", err)
	}
	if err := mgr.Enable("127.0.0.1:17897", "localhost;127.*"); err != nil {
		t.Fatalf("second Enable (port switch) failed: %v", err)
	}
	if backend.current.Server != "127.0.0.1:17897" {
		t.Fatalf("expected updated server, got %+v", backend.current)
	}

	if err := mgr.Disable(); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if backend.current != orig {
		t.Fatalf("expected restore to original %+v, got %+v", orig, backend.current)
	}
}

func TestRecoverIfDirtyAfterCrash(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{Enabled: false, Server: "", Bypass: "intranet;<local>"}
	crashedCurrent := ProxySettings{Enabled: true, Server: "127.0.0.1:7897", Bypass: DefaultBypass}
	backend := newMockBackend(crashedCurrent)

	// Simulate dirty state left behind by a killed process.
	snap := stateSnapshot{
		Dirty:     true,
		Original:  orig,
		Applied:   crashedCurrent,
		UpdatedAt: "2026-12-24T01:00:00Z",
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, StateFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(runDir, backend)
	recoverTS := time.Date(2026, 12, 24, 5, 30, 0, 0, time.UTC)
	mgr.now = func() time.Time { return recoverTS }

	recovered, err := mgr.RecoverIfDirty()
	if err != nil {
		t.Fatalf("RecoverIfDirty failed: %v", err)
	}
	if !recovered {
		t.Fatalf("expected recovered=true")
	}
	if backend.current != orig {
		t.Fatalf("expected recovered settings %+v, got %+v", orig, backend.current)
	}
	if backend.notifyCalls != 1 {
		t.Fatalf("expected 1 Notify call on recovery, got %d", backend.notifyCalls)
	}

	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status after recovery failed: %v", err)
	}
	if st.Dirty {
		t.Fatalf("expected dirty=false after recovery")
	}
	if st.RecoveredAt != "2026-12-24T05:30:00Z" {
		t.Fatalf("got RecoveredAt=%q, want 2026-12-24T05:30:00Z", st.RecoveredAt)
	}

	// Second recovery check is a no-op.
	recovered2, err := mgr.RecoverIfDirty()
	if err != nil {
		t.Fatalf("second RecoverIfDirty failed: %v", err)
	}
	if recovered2 {
		t.Fatalf("expected second recovered=false")
	}
}

func TestEnableWritesStateBeforeBackendWriteFailure(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{Enabled: false}
	backend := newMockBackend(orig)
	backend.writeErr = errors.New("simulated registry write error")
	mgr := NewManager(runDir, backend)

	err := mgr.Enable("127.0.0.1:7897", "")
	if err == nil {
		t.Fatalf("expected error from Enable when backend.Write fails")
	}

	// State file must exist with dirty=true so RecoverIfDirty can heal any partial write.
	st, serr := mgr.Status()
	if serr != nil {
		t.Fatalf("Status failed: %v", serr)
	}
	if !st.Dirty {
		t.Fatalf("expected dirty=true persisted before Write failure")
	}
	if backend.notifyCalls != 0 {
		t.Fatalf("Notify should not run after Write failure")
	}

	// Once registry recovers, RecoverIfDirty sees current != applied and clears dirty
	// without needlessly overwriting the untouched original settings.
	backend.writeErr = nil
	recovered, rerr := mgr.RecoverIfDirty()
	if rerr != nil || recovered {
		t.Fatalf("RecoverIfDirty got (%v, %v), want (false, nil)", recovered, rerr)
	}
	if backend.current != orig {
		t.Fatalf("got %+v, want %+v", backend.current, orig)
	}
	if backend.writeCalls != 1 {
		t.Fatalf("expected no overwrite write during RecoverIfDirty, got writeCalls=%d", backend.writeCalls)
	}
	st, serr = mgr.Status()
	if serr != nil {
		t.Fatalf("Status after recovery failed: %v", serr)
	}
	if st.Dirty {
		t.Fatalf("expected dirty=false after RecoverIfDirty")
	}
}

func TestFailedPortSwitchPreservesRecovery(t *testing.T) {
	for _, action := range []string{"disable", "recover", "retry"} {
		t.Run(action, func(t *testing.T) {
			orig := ProxySettings{AutoConfigURL: "https://corp.example/proxy.pac"}
			backend := newMockBackend(orig)
			dir := t.TempDir()
			mgr := NewManager(dir, backend)
			if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
				t.Fatal(err)
			}
			backend.writeErr = errors.New("simulated registry write failure")
			if err := mgr.Enable("127.0.0.1:7898", ""); !errors.Is(err, backend.writeErr) {
				t.Fatalf("port switch error = %v", err)
			}
			backend.writeErr = nil
			st, err := mgr.Status()
			if err != nil || !st.Dirty || !st.Owned || st.Server != "127.0.0.1:7897" {
				t.Fatalf("lost ownership of unchanged proxy: %+v, err=%v", st, err)
			}
			if action == "recover" {
				if ok, err := NewManager(dir, backend).RecoverIfDirty(); err != nil || !ok {
					t.Fatalf("RecoverIfDirty() = %v, %v", ok, err)
				}
			} else {
				if action == "retry" {
					if err := mgr.Enable("127.0.0.1:7898", ""); err != nil {
						t.Fatal(err)
					}
				}
				if err := mgr.Disable(); err != nil {
					t.Fatal(err)
				}
			}
			if backend.current != orig {
				t.Fatalf("proxy = %+v, want original %+v", backend.current, orig)
			}
		})
	}
}

func TestFailedPortSwitchChecksActualEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name        string
		current     ProxySettings
		wantRestore bool
	}{
		{"partial write", ProxySettings{Enabled: true, Server: "127.0.0.1:7898", Bypass: DefaultBypass}, true},
		{"external takeover", ProxySettings{Enabled: true, Server: "127.0.0.1:8080"}, false},
		{"external PAC", ProxySettings{Enabled: true, Server: "127.0.0.1:7897", AutoConfigURL: "https://corp.example/other.pac"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := ProxySettings{Bypass: "localhost"}
			backend := newMockBackend(orig)
			mgr := NewManager(t.TempDir(), backend)
			if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
				t.Fatal(err)
			}
			backend.afterFailedWrite = &tc.current
			backend.writeErr = errors.New("simulated partial registry write")
			if err := mgr.Enable("127.0.0.1:7898", ""); !errors.Is(err, backend.writeErr) {
				t.Fatalf("port switch error = %v", err)
			}
			backend.writeErr = nil
			if restored, err := mgr.RecoverIfDirty(); err != nil || restored != tc.wantRestore {
				t.Fatalf("RecoverIfDirty() = %v, %v", restored, err)
			}
			want := tc.current
			if tc.wantRestore {
				want = orig
			}
			if backend.current != want {
				t.Fatalf("proxy = %+v, want %+v", backend.current, want)
			}
		})
	}
}

func TestUnsupportedBackend(t *testing.T) {
	mgr := NewManager(t.TempDir(), &mockBackend{supported: false})
	if err := mgr.Enable("127.0.0.1:7897", ""); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Enable got %v, want ErrUnsupported", err)
	}
	if err := mgr.Disable(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Disable got %v, want ErrUnsupported", err)
	}
	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.Supported {
		t.Fatalf("expected Supported=false")
	}
}

func TestInvalidServerRejected(t *testing.T) {
	mgr := NewManager(t.TempDir(), newMockBackend(ProxySettings{}))
	for _, bad := range []string{
		"",
		"   ",
		"http://",
		"127.0.0.1:7897\r\nfoo",
		"127.0.0.1:7897;https=127.0.0.1:9999",
		"http=127.0.0.1:7897",
		"127.0.0.1:7897 extra",
		"127.0.0.1:7897/path",
		"127.0.0.1:0",
		"127.0.0.1:70000",
		"localhost",
		":7897",
	} {
		if err := mgr.Enable(bad, ""); err == nil {
			t.Errorf("expected error for server %q", bad)
		}
	}
}

func TestEnableRefusesExternalModificationWhenDirty(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{Enabled: false}
	backend := newMockBackend(orig)
	mgr := NewManager(runDir, backend)

	if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
		t.Fatalf("first Enable failed: %v", err)
	}
	st, err := mgr.Status()
	if err != nil || !st.Dirty || !st.Owned {
		t.Fatalf("expected Dirty=true Owned=true after Enable, got st=%+v err=%v", st, err)
	}

	// Simulate user switching externally to a PAC script.
	externalPAC := ProxySettings{Enabled: false, AutoConfigURL: "https://corp.example/proxy.pac"}
	backend.current = externalPAC

	st, err = mgr.Status()
	if err != nil || !st.Dirty || st.Owned {
		t.Fatalf("expected Dirty=true Owned=false after external change, got st=%+v err=%v", st, err)
	}

	if err := mgr.Enable("127.0.0.1:17897", ""); !errors.Is(err, ErrExternallyModified) {
		t.Fatalf("expected ErrExternallyModified, got %v", err)
	}
	if backend.current != externalPAC {
		t.Fatalf("Enable clobbered external PAC: got %+v, want %+v", backend.current, externalPAC)
	}
}

func TestDisableSkipsExternalProxyModification(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{Enabled: false}
	backend := newMockBackend(orig)
	mgr := NewManager(runDir, backend)

	if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	// Simulate another client (e.g., Clash Verge Rev) taking over system proxy.
	external := ProxySettings{Enabled: true, Server: "127.0.0.1:7890", Bypass: "localhost"}
	backend.current = external
	writesBefore := backend.writeCalls
	notifiesBefore := backend.notifyCalls

	if err := mgr.Disable(); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if backend.current != external {
		t.Fatalf("Disable overwrote external proxy: got %+v, want %+v", backend.current, external)
	}
	if backend.writeCalls != writesBefore || backend.notifyCalls != notifiesBefore {
		t.Fatalf("expected no Write/Notify when externally modified, got writes %d->%d notifies %d->%d",
			writesBefore, backend.writeCalls, notifiesBefore, backend.notifyCalls)
	}
	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.Dirty {
		t.Fatalf("expected dirty=false after skipping external proxy overwrite")
	}
}

func TestRecoverIfDirtySkipsExternalProxyModification(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{Enabled: false}
	applied := ProxySettings{Enabled: true, Server: "127.0.0.1:7897", Bypass: DefaultBypass}
	external := ProxySettings{Enabled: true, Server: "127.0.0.1:7890", Bypass: DefaultBypass}
	backend := newMockBackend(external)

	snap := stateSnapshot{
		Dirty:     true,
		Original:  orig,
		Applied:   applied,
		UpdatedAt: "2026-12-25T01:00:00Z",
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, StateFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(runDir, backend)
	recovered, err := mgr.RecoverIfDirty()
	if err != nil {
		t.Fatalf("RecoverIfDirty failed: %v", err)
	}
	if recovered {
		t.Fatalf("expected recovered=false when external proxy differs from applied")
	}
	if backend.current != external {
		t.Fatalf("RecoverIfDirty overwrote external proxy: got %+v, want %+v", backend.current, external)
	}
	if backend.writeCalls != 0 || backend.notifyCalls != 0 {
		t.Fatalf("expected 0 writes/notifies, got writes=%d notifies=%d", backend.writeCalls, backend.notifyCalls)
	}
	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.Dirty {
		t.Fatalf("expected dirty=false after skipping external proxy recovery")
	}
	if st.RecoveredAt != "" {
		t.Fatalf("expected RecoveredAt empty when restore was skipped, got %q", st.RecoveredAt)
	}
}

func TestDisableAndRecoverClearDirtyOnNotifyError(t *testing.T) {
	t.Run("Disable", func(t *testing.T) {
		runDir := t.TempDir()
		orig := ProxySettings{Enabled: false}
		backend := newMockBackend(orig)
		mgr := NewManager(runDir, backend)

		if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
			t.Fatalf("Enable failed: %v", err)
		}
		backend.notifyErr = errors.New("simulated notify error")

		err := mgr.Disable()
		if err == nil || !errors.Is(err, backend.notifyErr) {
			t.Fatalf("Disable err = %v, want wrapped %v", err, backend.notifyErr)
		}
		if backend.current != orig {
			t.Fatalf("expected original restored despite notify error, got %+v", backend.current)
		}
		st, serr := mgr.Status()
		if serr != nil {
			t.Fatalf("Status failed: %v", serr)
		}
		if st.Dirty {
			t.Fatalf("expected dirty=false even when Notify fails")
		}
	})

	t.Run("RecoverIfDirty", func(t *testing.T) {
		runDir := t.TempDir()
		orig := ProxySettings{Enabled: false}
		applied := ProxySettings{Enabled: true, Server: "127.0.0.1:7897", Bypass: DefaultBypass}
		backend := newMockBackend(applied)
		backend.notifyErr = errors.New("simulated notify error")

		snap := stateSnapshot{
			Dirty:     true,
			Original:  orig,
			Applied:   applied,
			UpdatedAt: "2026-12-25T01:00:00Z",
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runDir, StateFileName), raw, 0o600); err != nil {
			t.Fatal(err)
		}

		mgr := NewManager(runDir, backend)
		recovered, err := mgr.RecoverIfDirty()
		if !recovered {
			t.Fatalf("expected recovered=true when Write succeeded and only Notify failed")
		}
		if err == nil || !errors.Is(err, backend.notifyErr) {
			t.Fatalf("RecoverIfDirty err = %v, want wrapped %v", err, backend.notifyErr)
		}
		if backend.current != orig {
			t.Fatalf("expected original restored despite notify error, got %+v", backend.current)
		}
		st, serr := mgr.Status()
		if serr != nil {
			t.Fatalf("Status failed: %v", serr)
		}
		if st.Dirty {
			t.Fatalf("expected dirty=false even when Notify fails")
		}
		if st.RecoveredAt == "" {
			t.Fatalf("expected RecoveredAt set after recovery")
		}
	})
}

func TestCorruptStateFileQuarantined(t *testing.T) {
	runDir := t.TempDir()
	statePath := filepath.Join(runDir, StateFileName)
	corruptPayload := []byte("{invalid json")
	if err := os.WriteFile(statePath, corruptPayload, 0o600); err != nil {
		t.Fatal(err)
	}

	backend := newMockBackend(ProxySettings{Enabled: true, Server: "127.0.0.1:8888"})
	mgr := NewManager(runDir, backend)
	fixed := time.Date(2026, 12, 25, 2, 30, 0, 0, time.UTC)
	mgr.now = func() time.Time { return fixed }

	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status should treat quarantined corrupt state as clean, got err: %v", err)
	}
	if st.Dirty {
		t.Fatalf("expected dirty=false after quarantine")
	}

	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected original corrupt state file moved aside, stat err=%v", err)
	}
	quarantinePath := filepath.Join(runDir, "sysproxy-state.json.corrupt-1798165800")
	got, err := os.ReadFile(quarantinePath)
	if err != nil {
		t.Fatalf("expected quarantined file at %s, read err=%v", quarantinePath, err)
	}
	if string(got) != string(corruptPayload) {
		t.Fatalf("quarantined contents = %q, want %q", string(got), string(corruptPayload))
	}

	// Subsequent Enable/Disable/RecoverIfDirty must work cleanly.
	if err := mgr.Disable(); err != nil {
		t.Fatalf("Disable after quarantine failed: %v", err)
	}
	if recovered, err := mgr.RecoverIfDirty(); err != nil || recovered {
		t.Fatalf("RecoverIfDirty after quarantine got (%v, %v), want (false, nil)", recovered, err)
	}
	if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
		t.Fatalf("Enable after quarantine failed: %v", err)
	}
}

func TestAutoConfigURLSnapshotRestoreRoundTrip(t *testing.T) {
	runDir := t.TempDir()
	orig := ProxySettings{
		Enabled:       false,
		AutoConfigURL: "http://pac.internal.example/proxy.pac",
	}
	backend := newMockBackend(orig)
	mgr := NewManager(runDir, backend)

	if err := mgr.Enable("127.0.0.1:7897", ""); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	if backend.current.AutoConfigURL != "" {
		t.Fatalf("expected AutoConfigURL cleared on Enable, got %q", backend.current.AutoConfigURL)
	}
	st, err := mgr.Status()
	if err != nil {
		t.Fatalf("Status after Enable failed: %v", err)
	}
	if st.AutoConfigURL != "" {
		t.Fatalf("expected status AutoConfigURL empty after Enable, got %q", st.AutoConfigURL)
	}

	// External PAC change after Enable must prevent Disable from overwriting it.
	t.Run("ExternalPACChangeProtected", func(t *testing.T) {
		runDirPAC := t.TempDir()
		b := newMockBackend(orig)
		m := NewManager(runDirPAC, b)
		if err := m.Enable("127.0.0.1:7897", ""); err != nil {
			t.Fatalf("Enable failed: %v", err)
		}
		externalPAC := b.current
		externalPAC.AutoConfigURL = "http://other.example/override.pac"
		b.current = externalPAC

		if err := m.Disable(); err != nil {
			t.Fatalf("Disable failed: %v", err)
		}
		if b.current != externalPAC {
			t.Fatalf("Disable overwrote external PAC: got %+v, want %+v", b.current, externalPAC)
		}
		st, err := m.Status()
		if err != nil || st.Dirty {
			t.Fatalf("expected clean state after skipping external PAC overwrite, got st=%+v err=%v", st, err)
		}
	})

	if err := mgr.Disable(); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if backend.current != orig {
		t.Fatalf("expected AutoConfigURL restored to %+v, got %+v", orig, backend.current)
	}
	st, err = mgr.Status()
	if err != nil {
		t.Fatalf("Status after Disable failed: %v", err)
	}
	if st.AutoConfigURL != orig.AutoConfigURL {
		t.Fatalf("expected status AutoConfigURL=%q, got %q", orig.AutoConfigURL, st.AutoConfigURL)
	}

	// Verify AutoConfigURL is omitted when empty (backwards compatibility).
	legacyJSON := `{"dirty":true,"original":{"enabled":false,"server":"","bypass":""},"applied":{"enabled":true,"server":"127.0.0.1:7897","bypass":"localhost"}}`
	legacyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyDir, StateFileName), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyBackend := newMockBackend(ProxySettings{Enabled: true, Server: "127.0.0.1:7897", Bypass: "localhost"})
	legacyMgr := NewManager(legacyDir, legacyBackend)
	recovered, err := legacyMgr.RecoverIfDirty()
	if err != nil || !recovered {
		t.Fatalf("RecoverIfDirty legacy state got (%v, %v), want (true, nil)", recovered, err)
	}
	raw, err := os.ReadFile(legacyMgr.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "auto_config_url") {
		t.Fatalf("expected auto_config_url omitted when empty, got: %s", string(raw))
	}
}

func TestRenameWithRetry(t *testing.T) {
	transientErr := errors.New("sharing violation")
	permanentErr := errors.New("not exist")
	isTransient := func(err error) bool { return errors.Is(err, transientErr) }

	t.Run("SucceedsAfterTransientFailures", func(t *testing.T) {
		var attempts int
		var slept []time.Duration
		err := renameWithRetryImpl(
			func(_, _ string) error {
				attempts++
				if attempts < 3 {
					return transientErr
				}
				return nil
			},
			func(d time.Duration) { slept = append(slept, d) },
			isTransient,
			"a", "b",
		)
		if err != nil {
			t.Fatalf("expected success, got %v", err)
		}
		if attempts != 3 || len(slept) != 2 {
			t.Fatalf("got attempts=%d slept=%v, want 3 attempts and 2 sleeps", attempts, slept)
		}
	})

	t.Run("NoRetryOnPermanentError", func(t *testing.T) {
		var attempts int
		var slept []time.Duration
		err := renameWithRetryImpl(
			func(_, _ string) error {
				attempts++
				return permanentErr
			},
			func(d time.Duration) { slept = append(slept, d) },
			isTransient,
			"a", "b",
		)
		if !errors.Is(err, permanentErr) {
			t.Fatalf("got %v, want %v", err, permanentErr)
		}
		if attempts != 1 || len(slept) != 0 {
			t.Fatalf("got attempts=%d slept=%v, want 1 attempt and 0 sleeps", attempts, slept)
		}
	})

	t.Run("ExhaustsBoundedBackoff", func(t *testing.T) {
		var attempts int
		var totalSleep time.Duration
		err := renameWithRetryImpl(
			func(_, _ string) error {
				attempts++
				return transientErr
			},
			func(d time.Duration) { totalSleep += d },
			isTransient,
			"a", "b",
		)
		if !errors.Is(err, transientErr) {
			t.Fatalf("got %v, want %v", err, transientErr)
		}
		if attempts != 5 {
			t.Fatalf("got attempts=%d, want 5", attempts)
		}
		if totalSleep != 200*time.Millisecond {
			t.Fatalf("got totalSleep=%v, want 200ms", totalSleep)
		}
	})
}

func TestGuardedEnableRechecksBeforeSnapshot(t *testing.T) {
	backend := newMockBackend(ProxySettings{})
	mgr := NewManager(t.TempDir(), backend)
	for _, changed := range []ProxySettings{
		{Enabled: true, Server: "127.0.0.1:7890"},
		{AutoConfigURL: "https://example.org/proxy.pac"},
	} {
		backend.current = ProxySettings{}
		if _, err := mgr.Status(); err != nil {
			t.Fatal(err)
		}
		backend.current = changed
		if err := mgr.EnableIfAvailable("127.0.0.1:7890", "", false); !errors.Is(err, ErrExternallyModified) {
			t.Fatalf("expected conflict, got %v", err)
		}
		if backend.current != changed || backend.writeCalls != 0 {
			t.Fatal("overwrote newly arrived external settings")
		}
		if _, err := os.Stat(mgr.StatePath()); !os.IsNotExist(err) {
			t.Fatalf("created recovery state on conflict: %v", err)
		}
	}
	backend.current = ProxySettings{}
	if err := mgr.EnableIfAvailable("127.0.0.1:7890", "", false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Disable(); err != nil {
		t.Fatal(err)
	}
	if err := mgr.EnableIfAvailable("127.0.0.1:7891", "", true); !errors.Is(err, ErrExternallyModified) || backend.current.Enabled {
		t.Fatalf("stale port sync undid a release: %v", err)
	}
}
