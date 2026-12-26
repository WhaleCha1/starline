package apply

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/mihomo"
)

type fakeKernel struct {
	caps         kernel.Capabilities
	reloadErr    error
	reloadFn     func(ctx context.Context, path string) error
	rollbackErr  error
	reloadCalls  int
	rollbackCall int
	activePath   string
	lastGood     string
	lastBytes    []byte
}

func (f *fakeKernel) Mode() string                               { return "managed" }
func (f *fakeKernel) ProxyURL() string                           { return "http://127.0.0.1:7897" }
func (f *fakeKernel) Capabilities() kernel.Capabilities          { return f.caps }
func (f *fakeKernel) Client() *mihomo.Client                     { return nil }
func (f *fakeKernel) ActiveConfigPath() string                   { return f.activePath }
func (f *fakeKernel) LastGoodPath() string                       { return f.lastGood }
func (f *fakeKernel) MixedPort() int                             { return 7897 }
func (f *fakeKernel) Start(context.Context) error                { return nil }
func (f *fakeKernel) Stop(context.Context) error                 { return nil }
func (f *fakeKernel) SetTUN(context.Context, bool) error         { return nil }
func (f *fakeKernel) SwitchMixedPort(context.Context, int) error { return nil }
func (f *fakeKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{}, nil
}
func (f *fakeKernel) Reload(ctx context.Context, path string) error {
	return f.ReloadConfig(ctx, path)
}
func (f *fakeKernel) ReloadConfig(ctx context.Context, path string) error {
	f.reloadCalls++
	if f.reloadFn != nil {
		return f.reloadFn(ctx, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f.lastBytes = data
	return f.reloadErr
}
func (f *fakeKernel) Rollback(context.Context) error {
	f.rollbackCall++
	return f.rollbackErr
}

func TestApplyYAMLSucceedsAndEmitsEvent(t *testing.T) {
	bus := events.NewBus(8)
	coord := NewCoordinator(bus)
	fk := &fakeKernel{
		caps:       kernel.Capabilities{ReloadConfig: true},
		activePath: filepath.Join(t.TempDir(), "active.yaml"),
		lastGood:   filepath.Join(t.TempDir(), "last_good.yaml"),
	}
	cfgDir := t.TempDir()
	committed := false
	applied := false

	res, err := coord.ApplyYAML(context.Background(), StagedRequest{
		ProfileID: "p1",
		YAML:      []byte("mixed-port: 7897\n"),
		ConfigDir: cfgDir,
		Kernel:    fk,
		Commit: func(context.Context) error {
			committed = true
			return nil
		},
		OnApplied: func(_ context.Context, r Result) {
			applied = r.Reloaded
		},
	})
	if err != nil {
		t.Fatalf("ApplyYAML failed: %v", err)
	}
	if !res.Reloaded || !committed || !applied || fk.reloadCalls != 1 || fk.rollbackCall != 0 {
		t.Fatalf("unexpected state: res=%+v committed=%v applied=%v fk=%+v", res, committed, applied, fk)
	}
	if string(fk.lastBytes) != "mixed-port: 7897\n" {
		t.Fatalf("unexpected YAML passed to reload: %q", string(fk.lastBytes))
	}
	evs, _ := bus.ReplaySince(0, events.TypeConfigReloaded)
	if len(evs) != 1 {
		t.Fatalf("expected 1 config_reloaded event, got %d", len(evs))
	}
	// Temp file cleaned up.
	entries, _ := os.ReadDir(cfgDir)
	if len(entries) != 0 {
		t.Fatalf("expected temp file removed, got %d entries", len(entries))
	}
}

func TestApplyYAMLRollsBackOnCommitFailure(t *testing.T) {
	coord := NewCoordinator(nil)
	fk := &fakeKernel{
		caps:     kernel.Capabilities{ReloadConfig: true},
		lastGood: filepath.Join(t.TempDir(), "last_good.yaml"),
	}
	applied := false
	_, err := coord.ApplyYAML(context.Background(), StagedRequest{
		ProfileID: "p1",
		YAML:      []byte("mixed-port: 7897\n"),
		ConfigDir: t.TempDir(),
		Kernel:    fk,
		Commit: func(context.Context) error {
			return errors.New("db write failed")
		},
		OnApplied: func(context.Context, Result) {
			applied = true
		},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if fk.rollbackCall != 1 {
		t.Fatalf("expected kernel Rollback once, got %d", fk.rollbackCall)
	}
	if applied {
		t.Fatal("OnApplied must not run when Commit fails")
	}
}

func TestApplyYAMLSkipsCommitOnReloadFailure(t *testing.T) {
	coord := NewCoordinator(nil)
	fk := &fakeKernel{
		caps:      kernel.Capabilities{ReloadConfig: true},
		lastGood:  filepath.Join(t.TempDir(), "last_good.yaml"),
		reloadErr: errors.New("bad yaml"),
	}
	committed := false
	res, err := coord.ApplyYAML(context.Background(), StagedRequest{
		ProfileID: "p1",
		YAML:      []byte("bad"),
		ConfigDir: t.TempDir(),
		Kernel:    fk,
		Commit: func(context.Context) error {
			committed = true
			return nil
		},
	})
	if err == nil || committed || res.Reloaded || res.ReloadError == "" {
		t.Fatalf("expected commit skipped and ReloadError set: res=%+v err=%v committed=%v", res, err, committed)
	}
}

func TestApplyYAMLSerializesConcurrentCallers(t *testing.T) {
	coord := NewCoordinator(events.NewBus(16))
	var (
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
	)
	recordEnter := func() {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
	}
	fk := &fakeKernel{
		caps: kernel.Capabilities{ReloadConfig: true},
		reloadFn: func(context.Context, string) error {
			recordEnter()
			time.Sleep(5 * time.Millisecond)
			inFlight.Add(-1)
			return nil
		},
	}

	var wg sync.WaitGroup
	cfgDir := t.TempDir()
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := coord.ApplyYAML(context.Background(), StagedRequest{
				ProfileID: "p-race",
				YAML:      []byte("mixed-port: 7897\n"),
				ConfigDir: cfgDir,
				Kernel:    fk,
				Commit: func(context.Context) error {
					recordEnter()
					time.Sleep(5 * time.Millisecond)
					inFlight.Add(-1)
					return nil
				},
			})
			if err != nil {
				t.Errorf("concurrent ApplyYAML failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("expected strict mutual exclusion (maxInFlight=1), got %d", got)
	}
	if fk.reloadCalls != 6 {
		t.Fatalf("expected 6 reload calls, got %d", fk.reloadCalls)
	}
}

func TestApplyYAMLCustomRollbackDetachedCtxAndJoinedError(t *testing.T) {
	bus := events.NewBus(8)
	coord := NewCoordinator(bus)
	fk := &fakeKernel{
		caps:     kernel.Capabilities{ReloadConfig: true},
		lastGood: filepath.Join(t.TempDir(), "last_good.yaml"),
	}
	commitErr := errors.New("sqlite commit failed")
	rbErr := errors.New("restore failed")

	reqCtx, cancel := context.WithCancel(context.Background())
	var (
		rbCalled      bool
		rbCtxAlive    bool
		rbHasDeadline bool
		applied       bool
	)
	res, err := coord.ApplyYAML(reqCtx, StagedRequest{
		ProfileID: "p-rb",
		YAML:      []byte("mixed-port: 7897\n"),
		ConfigDir: t.TempDir(),
		Kernel:    fk,
		Commit: func(context.Context) error {
			cancel()
			return commitErr
		},
		Rollback: func(rbCtx context.Context) error {
			rbCalled = true
			rbCtxAlive = rbCtx.Err() == nil
			_, rbHasDeadline = rbCtx.Deadline()
			return rbErr
		},
		OnApplied: func(context.Context, Result) {
			applied = true
		},
	})
	if !rbCalled || !rbCtxAlive || !rbHasDeadline {
		t.Fatalf("custom Rollback flags: called=%v alive=%v hasDeadline=%v", rbCalled, rbCtxAlive, rbHasDeadline)
	}
	if fk.rollbackCall != 0 {
		t.Fatalf("kernel.Rollback should not run when custom Rollback is provided, got %d", fk.rollbackCall)
	}
	if applied {
		t.Fatal("OnApplied must not run on commit failure")
	}
	if !errors.Is(err, commitErr) || !errors.Is(err, rbErr) {
		t.Fatalf("expected joined commit+rollback errors, got %v", err)
	}
	if !strings.Contains(res.ReloadError, "rollback failed") {
		t.Fatalf("expected ReloadError to mention rollback failure, got %q", res.ReloadError)
	}
	evs, _ := bus.ReplaySince(0, events.TypeConfigReloaded)
	if len(evs) != 1 {
		t.Fatalf("expected 1 config_reloaded event, got %d", len(evs))
	}
	payload, _ := evs[0].Data.(map[string]any)
	if payload["rollback_failed"] != true || payload["rollback_error"] == "" {
		t.Fatalf("expected rollback_failed event metadata, got %+v", payload)
	}
}

func TestApplyYAMLSkipsKernelRollbackWhenLastGoodEmpty(t *testing.T) {
	coord := NewCoordinator(nil)
	fk := &fakeKernel{
		caps:     kernel.Capabilities{ReloadConfig: true},
		lastGood: "",
	}
	_, err := coord.ApplyYAML(context.Background(), StagedRequest{
		ProfileID: "p-nolast",
		YAML:      []byte("mixed-port: 7897\n"),
		ConfigDir: t.TempDir(),
		Kernel:    fk,
		Commit: func(context.Context) error {
			return errors.New("commit boom")
		},
	})
	if err == nil {
		t.Fatal("expected commit error")
	}
	if fk.rollbackCall != 0 {
		t.Fatalf("expected kernel.Rollback skipped when LastGoodPath is empty, got %d", fk.rollbackCall)
	}
}

func TestApplyYAMLCommitsWhenReloadUnsupported(t *testing.T) {
	coord := NewCoordinator(events.NewBus(4))
	fk := &fakeKernel{
		caps: kernel.Capabilities{ReloadConfig: false},
	}
	committed := false
	applied := false
	var appliedRes Result
	res, err := coord.ApplyYAML(context.Background(), StagedRequest{
		ProfileID: "p-ext",
		YAML:      []byte("mixed-port: 7897\n"),
		ConfigDir: t.TempDir(),
		Kernel:    fk,
		Commit: func(context.Context) error {
			committed = true
			return nil
		},
		OnApplied: func(_ context.Context, r Result) {
			applied = true
			appliedRes = r
		},
	})
	if err != nil {
		t.Fatalf("ApplyYAML failed: %v", err)
	}
	if fk.reloadCalls != 0 || !committed || !applied || res.Reloaded || appliedRes.ReloadError == "" {
		t.Fatalf("unexpected unsupported-reload result: res=%+v committed=%v applied=%v reloadCalls=%d", res, committed, applied, fk.reloadCalls)
	}
}

func TestWriteTempYAMLPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	p, err := WriteTempYAML(dir, ".test-*.yaml", []byte("a: 1\n"))
	if err != nil {
		t.Fatalf("WriteTempYAML: %v", err)
	}
	defer os.Remove(p)
	data, err := os.ReadFile(p)
	if err != nil || string(data) != "a: 1\n" {
		t.Fatalf("unexpected temp YAML content=%q err=%v", string(data), err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("expected temp YAML perm 0600, got %o", fi.Mode().Perm())
		}
	}
}
