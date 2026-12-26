//go:build windows

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"starline/internal/svcpipc"
)

func TestServiceLogDirAndLogger(t *testing.T) {
	base := t.TempDir()
	runDir := filepath.Join(base, "run")
	wantLogDir := filepath.Join(base, "logs")
	if got := serviceLogDir(runDir); got != wantLogDir {
		t.Fatalf("serviceLogDir(%q) = %q, want %q", runDir, got, wantLogDir)
	}

	other := filepath.Join(base, "custom")
	wantDefault := filepath.Join(defaultProgramDataBaseDir(), "logs")
	if got := serviceLogDir(other); got != wantDefault {
		t.Fatalf("serviceLogDir(%q) = %q, want %q", other, got, wantDefault)
	}

	// Ordinary CI tokens cannot assign ownership to BUILTIN\Administrators.
	writer, closeFn := openServiceLogWriter(runDir, true, func(path string) error {
		return os.MkdirAll(path, 0o700)
	})
	logger := serviceLogger(writer, true)
	logger("info", "service started in session 0 test")
	if err := closeFn(); err != nil {
		t.Fatalf("close service logger: %v", err)
	}

	logPath := filepath.Join(wantLogDir, serviceLogFileName)
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read service log %q: %v", logPath, err)
	}
	if !strings.Contains(string(data), "service started in session 0 test") {
		t.Fatalf("unexpected service log contents: %q", string(data))
	}
}

func TestServiceLogRejectsInsecureDirectory(t *testing.T) {
	runDir := filepath.Join(t.TempDir(), "run")
	writer, closeFn := openServiceLogWriter(runDir, false, func(string) error {
		return windows.ERROR_INVALID_OWNER
	})
	defer closeFn()
	if writer != io.Discard {
		t.Fatal("logger must not write when the protected ACL cannot be applied")
	}
}

func TestServiceLogElevated(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("assigning Administrators ownership requires an elevated token")
	}
	runDir := filepath.Join(t.TempDir(), "run")
	logger, closeFn := newServiceLogger(runDir, true)
	logger("info", "protected log")
	if err := closeFn(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(serviceLogDir(runDir), serviceLogFileName)); err != nil {
		t.Fatal(err)
	}
}

func TestServiceDoesNotReportRunningWhenPipeIsBusy(t *testing.T) {
	transport := svcpipc.NewInMemoryTransport(svcpipc.PeerInfo{})
	ln, err := transport.Listen("busy")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	handler := NewHandler(HandlerConfig{RunDir: t.TempDir()})
	srv, err := svcpipc.NewServer(svcpipc.ServerOptions{
		PipeName: "busy", Transport: transport, Handler: handler.Handle,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := winServiceHandler{srv: srv, handler: handler, logger: func(string, string) {}}
	changes := make(chan svc.Status, 4)
	specific, code := w.Execute(nil, nil, changes)
	if !specific || code == 0 {
		t.Fatalf("bind failure reported as successful startup: %v, %d", specific, code)
	}
	close(changes)
	for change := range changes {
		if change.State == svc.Running {
			t.Fatal("reported Running without a bound IPC endpoint")
		}
	}
}

type fakeServiceStart struct {
	startErr, queryErr error
	states             []svc.State
}

func (s *fakeServiceStart) Start(...string) error { return s.startErr }

func (s *fakeServiceStart) Query() (svc.Status, error) {
	if s.queryErr != nil {
		return svc.Status{}, s.queryErr
	}
	st := s.states[0]
	if len(s.states) > 1 {
		s.states = s.states[1:]
	}
	return svc.Status{State: st, ServiceSpecificExitCode: 42}, nil
}

func TestStartAndWait(t *testing.T) {
	for _, tc := range []struct {
		name    string
		service fakeServiceStart
		wantErr string
	}{
		{"ready", fakeServiceStart{states: []svc.State{svc.StartPending, svc.Running}}, ""},
		{"start rejected", fakeServiceStart{startErr: errors.New("rejected")}, "rejected"},
		{"query failed", fakeServiceStart{queryErr: errors.New("unavailable")}, "unavailable"},
		{"failed during startup", fakeServiceStart{states: []svc.State{svc.StartPending, svc.Stopped}}, "service=42"},
		{"timeout", fakeServiceStart{states: []svc.State{svc.StartPending}}, "still starting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := startAndWait(&tc.service, time.Second)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("startAndWait = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestFormatPowerAndSessionEvents(t *testing.T) {
	if got := formatPowerEvent(pbtAPMSuspend); got != "suspend" {
		t.Fatalf("formatPowerEvent(suspend) = %q", got)
	}
	if got := formatPowerEvent(0x9999); got != "event(39321)" {
		t.Fatalf("formatPowerEvent(unknown) = %q", got)
	}
	if got := formatSessionChange(windows.WTS_SESSION_LOGON); got != "session_logon" {
		t.Fatalf("formatSessionChange(logon) = %q", got)
	}
	if got := formatSessionChange(windows.WTS_SESSION_UNLOCK); got != "session_unlock" {
		t.Fatalf("formatSessionChange(unlock) = %q", got)
	}
	if got := formatSessionChange(999); got != "event(999)" {
		t.Fatalf("formatSessionChange(unknown) = %q", got)
	}
}

func TestHelperAtomicJobChild(t *testing.T) {
	mode := os.Getenv("STARLINE_JOB_HELPER_MODE")
	if mode == "" {
		return
	}
	if os.Getenv("STARLINE_JOB_HELPER_ENV") != "verified" {
		os.Exit(42)
	}
	if mode == "sleep" {
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func TestStartSuspendedKernelProcessAtomicJobBind(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	runDir := t.TempDir()

	t.Run("ExitZeroWithEnv", func(t *testing.T) {
		job, err := newSvcJobObject()
		if err != nil {
			t.Fatalf("newSvcJobObject: %v", err)
		}
		defer func() { _ = job.close() }()

		env := append(os.Environ(),
			"STARLINE_JOB_HELPER_MODE=exit",
			"STARLINE_JOB_HELPER_ENV=verified",
		)
		proc, err := startSuspendedKernelProcess(exe, runDir, []string{"-test.run=^TestHelperAtomicJobChild$"}, env, job)
		if err != nil {
			t.Fatalf("startSuspendedKernelProcess: %v", err)
		}
		if proc.PID() <= 0 {
			t.Fatalf("expected positive PID, got %d", proc.PID())
		}
		select {
		case exitErr := <-proc.Wait():
			if exitErr != nil {
				t.Fatalf("child exited with error: %v", exitErr)
			}
		case <-time.After(5 * time.Second):
			_ = proc.Kill()
			t.Fatal("timed out waiting for child exit")
		}
	})

	t.Run("KilledOnJobClose", func(t *testing.T) {
		job, err := newSvcJobObject()
		if err != nil {
			t.Fatalf("newSvcJobObject: %v", err)
		}

		env := append(os.Environ(),
			"STARLINE_JOB_HELPER_MODE=sleep",
			"STARLINE_JOB_HELPER_ENV=verified",
		)
		proc, err := startSuspendedKernelProcess(exe, runDir, []string{"-test.run=^TestHelperAtomicJobChild$"}, env, job)
		if err != nil {
			_ = job.close()
			t.Fatalf("startSuspendedKernelProcess: %v", err)
		}
		// Closing the job object must immediately terminate the attached child process.
		if err := job.close(); err != nil {
			_ = proc.Kill()
			t.Fatalf("job.close: %v", err)
		}
		select {
		case <-proc.Wait():
		case <-time.After(5 * time.Second):
			_ = proc.Kill()
			t.Fatal("timed out waiting for child termination on job close")
		}
	})
}
