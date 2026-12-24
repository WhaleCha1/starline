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
	supported bool
	current   ProxySettings
	readErr   error
	writeErr  error
	notifyErr error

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

	// Once registry recovers, RecoverIfDirty restores original cleanly.
	backend.writeErr = nil
	recovered, rerr := mgr.RecoverIfDirty()
	if rerr != nil || !recovered {
		t.Fatalf("RecoverIfDirty got (%v, %v), want (true, nil)", recovered, rerr)
	}
	if backend.current != orig {
		t.Fatalf("got %+v, want %+v", backend.current, orig)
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
	for _, bad := range []string{"", "   ", "http://", "127.0.0.1:7897\r\nfoo"} {
		if err := mgr.Enable(bad, ""); err == nil {
			t.Errorf("expected error for server %q", bad)
		}
	}
}
