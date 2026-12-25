//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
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

	logger, closeFn := newServiceLogger(runDir, true)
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
