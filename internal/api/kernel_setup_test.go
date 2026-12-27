package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/coreinstall"
	"starline/internal/kernel"
)

type setupService struct {
	*fakeManagedKernel
	available, known bool
}

func (m *setupService) ServiceCoreAvailable() (bool, bool) { return m.available, m.known }

func TestKernelSetupStates(t *testing.T) {
	s, _, k, _, _ := newP2ATestEnv(t)
	svc := &setupService{fakeManagedKernel: k}
	s.kernel = svc
	s.installCore = coreinstall.Install
	check := func(mode, state string, err error, want string, allowed bool, step string) {
		t.Helper()
		st := kernel.Status{Mode: mode, State: state}
		d := s.describeKernelSetup(st, err)
		if d.State != want || d.CanInstall != allowed || d.Portable != s.portable {
			t.Fatalf("unexpected setup: %+v", d)
		}
		report := doctorReport{KernelMode: mode, KernelState: state, KernelSetup: d}
		if got := report.next(); got != step {
			t.Fatalf("got %s, want %s", got, step)
		}
	}
	const stopped = kernel.StateStopped
	check("managed", stopped, nil, "missing", true, "install_kernel")
	check("external", stopped, nil, "external", false, "inspect_external")
	check("managed", kernel.StateStarting, nil, "unknown", false, "wait_for_kernel")
	check("managed", kernel.StateRunning, nil, "unknown", false, "inspect_kernel")
	check("managed", stopped, errors.New("offline"), "unknown", false, "inspect_kernel")
	check("service", stopped, nil, "unknown", true, "inspect_kernel")
	svc.known = true
	check("service", stopped, nil, "missing", true, "install_kernel")
	svc.available = true
	check("service", stopped, nil, "ready", false, "choose_source")
	svc.available = false
	s.portable = true
	check("service", stopped, nil, "unknown", false, "inspect_kernel")
	check("managed", stopped, nil, "missing", true, "install_kernel")
	s.portable = false
	s.installCore = nil
	check("managed", stopped, nil, "unsupported", false, "inspect_kernel")
	s.mihomoExePath = filepath.Join(s.dataDir, "missing.exe")
	check("managed", stopped, nil, "custom_missing", false, "check_kernel_path")
	s.mihomoExePath, _ = os.Executable()
	check("service", stopped, nil, "repair_service", false, "repair_service")
	svc.known = false
	check("service", stopped, nil, "repair_service", false, "repair_service")
}

func TestKernelInstallContract(t *testing.T) {
	s, ts, k, proxy, token := newP2ATestEnv(t)
	const path = "/api/kernel/install"
	const jsonType = "application/json"
	const zipType = "application/zip"
	calls := 0
	s.installCore = func(ctx context.Context, dir string, archive io.Reader) error {
		calls++
		if dir != s.dataDir {
			return errors.New("unexpected directory")
		}
		if archive == nil {
			return fmt.Errorf("%w: private-value", coreinstall.ErrDownload)
		}
		b, err := io.ReadAll(archive)
		if err != nil || string(b) != "mock archive" {
			return coreinstall.ErrInvalidArchive
		}
		if err := os.MkdirAll(filepath.Join(dir, "core"), 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "core", "mihomo.exe"), []byte("fixture"), 0600)
	}
	post := func(route, auth, typ, body string, want int, code string) {
		t.Helper()
		req, err := http.NewRequest("POST", ts.URL+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		req.Header.Set("Content-Type", typ)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		var data map[string]any
		if err != nil || resp.StatusCode != want || json.Unmarshal(raw, &data) != nil || strings.Contains(string(raw), "private-value") || (code != "" && data["code"] != code) {
			t.Fatalf("%d %s", resp.StatusCode, raw)
		}
		if want == 200 && (data["state"] != "ready" || data["can_install"] != false) {
			t.Fatal(data)
		}
	}
	for _, body := range []string{"", "null", "[]", "{}{}", "{\"url\":\"private-value\"}", "{\"path\":\"x\"}", "{\"sha256\":\"x\"}"} {
		post(path, token, jsonType, body, 400, "invalid_request")
	}
	post(path+"?url=x", token, jsonType, "{}", 400, "invalid_request")
	post(path, "wrong", zipType, "x", 401, "")
	post("/api/kernel/start", token, zipType, "x", 415, "")
	post(path, token, zipType, "", 400, "invalid_archive")
	s.installMu.Lock()
	post(path, token, jsonType, "{}", 409, "install_in_progress")
	s.installMu.Unlock()
	if calls != 0 {
		t.Fatal(calls)
	}
	post(path, token, jsonType, "{}", 502, "download_failed")
	post(path, token, zipType, "invalid", 400, "invalid_archive")
	post(path, token, zipType, "mock archive", 200, "")
	post(path, token, jsonType, "{}", 409, "already_installed")
	if calls != 3 || k.state != kernel.StateStopped || k.reloadedCount != 0 || proxy.settings.Enabled {
		t.Fatal("unexpected side effect")
	}
}
