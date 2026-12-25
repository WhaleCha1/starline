package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"starline/internal/kernel"
	"starline/internal/mihomo"
	"starline/internal/svcmgr"
)

func TestServiceTimeoutHierarchyConstantsAndHelper(t *testing.T) {
	if defaultServiceConnectTimeout < 10*time.Second {
		t.Fatalf("defaultServiceConnectTimeout = %v, want >= 10s", defaultServiceConnectTimeout)
	}
	if defaultServicePollTimeout < defaultServiceConnectTimeout {
		t.Fatalf("defaultServicePollTimeout (%v) must be >= defaultServiceConnectTimeout (%v)", defaultServicePollTimeout, defaultServiceConnectTimeout)
	}
	if defaultServiceUninstallTUNTimeout < 5*time.Second {
		t.Fatalf("defaultServiceUninstallTUNTimeout = %v, want >= 5s", defaultServiceUninstallTUNTimeout)
	}
	if defaultServiceUninstallStopTimeout < 5*time.Second {
		t.Fatalf("defaultServiceUninstallStopTimeout = %v, want >= 5s", defaultServiceUninstallStopTimeout)
	}

	if got := serviceConnectAttemptTimeout(20 * time.Second); got != defaultServiceConnectTimeout {
		t.Fatalf("got %v, want %v", got, defaultServiceConnectTimeout)
	}
	if got := serviceConnectAttemptTimeout(300 * time.Millisecond); got != 300*time.Millisecond {
		t.Fatalf("got %v, want 300ms", got)
	}
	if got := serviceConnectAttemptTimeout(0); got != defaultServiceConnectTimeout {
		t.Fatalf("got %v, want %v", got, defaultServiceConnectTimeout)
	}
}

func TestHandleServiceReconnectAndPollTimeoutDeadline(t *testing.T) {
	var reconnectRemaining time.Duration
	srv := &Server{
		serviceConnectFn: func(ctx context.Context) (bool, error) {
			dl, ok := ctx.Deadline()
			if !ok {
				t.Fatal("expected deadline on serviceConnectFn context")
			}
			reconnectRemaining = time.Until(dl)
			return true, nil
		},
	}

	req := httptest.NewRequest(http.MethodPost, "/api/service/reconnect", nil)
	rec := httptest.NewRecorder()
	srv.handleServiceReconnect(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconnect status = %d, want 200", rec.Code)
	}
	if reconnectRemaining < 9*time.Second || reconnectRemaining > 10500*time.Millisecond {
		t.Fatalf("reconnect ctx deadline remaining = %v, want ~10s", reconnectRemaining)
	}

	var pollRemaining time.Duration
	srv.serviceConnectFn = func(ctx context.Context) (bool, error) {
		dl, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected deadline on pollServiceConnect context")
		}
		pollRemaining = time.Until(dl)
		return true, nil
	}
	if !srv.pollServiceConnect(context.Background()) {
		t.Fatal("expected pollServiceConnect=true")
	}
	if pollRemaining < 9*time.Second || pollRemaining > 10500*time.Millisecond {
		t.Fatalf("poll ctx deadline remaining = %v, want ~10s", pollRemaining)
	}
}

type timingServiceKernel struct {
	tunEnabled   bool
	tunDeadline  time.Time
	stopDeadline time.Time
	tunSleep     time.Duration
}

func (k *timingServiceKernel) Mode() string                               { return "service" }
func (k *timingServiceKernel) ProxyURL() string                           { return "http://127.0.0.1:7897" }
func (k *timingServiceKernel) MixedPort() int                             { return 7897 }
func (k *timingServiceKernel) ActiveConfigPath() string                   { return "" }
func (k *timingServiceKernel) LastGoodPath() string                       { return "" }
func (k *timingServiceKernel) Client() *mihomo.Client                     { return nil }
func (k *timingServiceKernel) Start(context.Context) error                { return nil }
func (k *timingServiceKernel) Reload(context.Context, string) error       { return nil }
func (k *timingServiceKernel) ReloadConfig(context.Context, string) error { return nil }
func (k *timingServiceKernel) Rollback(context.Context) error             { return nil }
func (k *timingServiceKernel) SwitchMixedPort(context.Context, int) error { return nil }
func (k *timingServiceKernel) TUNEnabled() bool                           { return k.tunEnabled }
func (k *timingServiceKernel) Capabilities() kernel.Capabilities {
	return kernel.Capabilities{ManageLifecycle: true, ManageTUN: true, ReloadConfig: true}
}
func (k *timingServiceKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{Mode: "service", State: kernel.StateRunning, Connected: true, MixedPort: 7897}, nil
}
func (k *timingServiceKernel) SetTUN(ctx context.Context, enabled bool) error {
	k.tunDeadline, _ = ctx.Deadline()
	if k.tunSleep > 0 {
		time.Sleep(k.tunSleep)
	}
	k.tunEnabled = enabled
	return nil
}
func (k *timingServiceKernel) Stop(ctx context.Context) error {
	k.stopDeadline, _ = ctx.Deadline()
	return nil
}

type noopServiceInstaller struct{}

func (noopServiceInstaller) BinaryStatus(string) svcmgr.BinaryInfo        { return svcmgr.BinaryInfo{} }
func (noopServiceInstaller) Install(context.Context, svcmgr.InstallOptions) error { return nil }
func (noopServiceInstaller) Uninstall(context.Context) error              { return nil }

func TestHandleServiceUninstallSeparateGenerousTimeouts(t *testing.T) {
	tk := &timingServiceKernel{
		tunEnabled: true,
		tunSleep:   150 * time.Millisecond,
	}
	srv := &Server{
		kernel:           tk,
		serviceInstaller: noopServiceInstaller{},
	}

	req := httptest.NewRequest(http.MethodPost, "/api/service/uninstall", bytes.NewBufferString(`{"confirm":true}`))
	rec := httptest.NewRecorder()
	srv.handleServiceUninstall(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("uninstall status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if tk.tunDeadline.IsZero() || tk.stopDeadline.IsZero() {
		t.Fatalf("expected both SetTUN and Stop deadlines set, tun=%v stop=%v", tk.tunDeadline, tk.stopDeadline)
	}
	// Stop must get its own fresh deadline strictly later than SetTUN's deadline + independent generous budget.
	if !tk.stopDeadline.After(tk.tunDeadline.Add(time.Second)) {
		t.Fatalf("expected Stop() to receive a separate generous deadline after SetTUN(), got tun=%v stop=%v", tk.tunDeadline, tk.stopDeadline)
	}
}
