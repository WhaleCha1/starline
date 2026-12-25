package apply

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/mihomo"
)

type fakeKernel struct {
	caps         kernel.Capabilities
	reloadErr    error
	reloadCalls  int
	rollbackCall int
	activePath   string
	lastGood     string
	lastBytes    []byte
}

func (f *fakeKernel) Mode() string                            { return "managed" }
func (f *fakeKernel) ProxyURL() string                        { return "http://127.0.0.1:7897" }
func (f *fakeKernel) Capabilities() kernel.Capabilities       { return f.caps }
func (f *fakeKernel) Client() *mihomo.Client                  { return nil }
func (f *fakeKernel) ActiveConfigPath() string                { return f.activePath }
func (f *fakeKernel) LastGoodPath() string                    { return f.lastGood }
func (f *fakeKernel) MixedPort() int                          { return 7897 }
func (f *fakeKernel) Start(context.Context) error             { return nil }
func (f *fakeKernel) Stop(context.Context) error              { return nil }
func (f *fakeKernel) SetTUN(context.Context, bool) error      { return nil }
func (f *fakeKernel) SwitchMixedPort(context.Context, int) error { return nil }
func (f *fakeKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{}, nil
}
func (f *fakeKernel) Reload(ctx context.Context, path string) error {
	return f.ReloadConfig(ctx, path)
}
func (f *fakeKernel) ReloadConfig(_ context.Context, path string) error {
	f.reloadCalls++
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f.lastBytes = data
	return f.reloadErr
}
func (f *fakeKernel) Rollback(context.Context) error {
	f.rollbackCall++
	return nil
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
	_, err := coord.ApplyYAML(context.Background(), StagedRequest{
		ProfileID: "p1",
		YAML:      []byte("mixed-port: 7897\n"),
		ConfigDir: t.TempDir(),
		Kernel:    fk,
		Commit: func(context.Context) error {
			return errors.New("db write failed")
		},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if fk.rollbackCall != 1 {
		t.Fatalf("expected kernel Rollback once, got %d", fk.rollbackCall)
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
