package coexist

import (
	"os"
	"strings"
	"testing"
)

func TestDetectCleanExclusiveMode(t *testing.T) {
	st := Detect(DetectOptions{
		DefaultPort:         7897,
		OwnPID:              100,
		ManagedPID:          200,
		ExpectedProxyServer: "127.0.0.1:7890",
		PortChecker:         func(port int) bool { return false },
		ProcessLister: func() ([]ProcessInfo, error) {
			return []ProcessInfo{
				{PID: 100, Name: "starline.exe"},
				{PID: 200, Name: "mihomo.exe"}, // own managed child must be excluded
				{PID: 300, Name: "explorer.exe"},
			}, nil
		},
		AdapterLister: func() ([]string, error) {
			return []string{"Ethernet", "Loopback Pseudo-Interface 1"}, nil
		},
		SysProxyReader: func() (bool, string, error) {
			return true, "localhost:7890", nil // matches ExpectedProxyServer
		},
	})

	if st.DefaultPort != 7897 {
		t.Fatalf("DefaultPort = %d, want 7897", st.DefaultPort)
	}
	if st.PortInUse {
		t.Fatal("expected PortInUse=false")
	}
	if st.SuggestedParallelPort != 7898 {
		t.Fatalf("SuggestedParallelPort = %d, want 7898", st.SuggestedParallelPort)
	}
	if st.ExternalSysProxy {
		t.Fatalf("expected ExternalSysProxy=false for own expected server, got %+v", st)
	}
	if len(st.ExternalKernels) != 0 {
		t.Fatalf("expected no external kernels, got %v", st.ExternalKernels)
	}
	if st.HasWintunAdapter {
		t.Fatal("expected HasWintunAdapter=false")
	}
	if st.ConflictDetected {
		t.Fatal("expected ConflictDetected=false")
	}
	if st.RecommendedMode != ModeExclusive {
		t.Fatalf("RecommendedMode = %q, want %q", st.RecommendedMode, ModeExclusive)
	}
	if st.Summary == "" {
		t.Fatal("expected non-empty Chinese summary")
	}
}

func TestDetectConflictsParallelTrialAndExcludesOwnPID(t *testing.T) {
	selfPID := os.Getpid()
	st := Detect(DetectOptions{
		DefaultPort:         7897,
		ManagedPID:          9999,
		ExpectedProxyServer: "127.0.0.1:7890",
		PortChecker: func(port int) bool {
			return port == 7897 || port == 7898
		},
		ProcessLister: func() ([]ProcessInfo, error) {
			return []ProcessInfo{
				{PID: selfPID, Name: "mihomo.exe"}, // self PID excluded
				{PID: 9999, Name: "mihomo.exe"},    // managed child PID excluded
				{PID: 4001, Name: "verge-mihomo.exe"},
				{PID: 4002, Name: "VERGE-MIHOMO.EXE"}, // deduplicated case-insensitively
				{PID: 4003, Name: "clash-verge.exe"},
			}, nil
		},
		AdapterLister: func() ([]string, error) {
			return []string{"Ethernet", "Meta Tunnel"}, nil
		},
		SysProxyReader: func() (bool, string, error) {
			return true, "127.0.0.1:7897", nil
		},
	})

	if !st.PortInUse {
		t.Fatal("expected PortInUse=true")
	}
	if st.SuggestedParallelPort != 7899 {
		t.Fatalf("SuggestedParallelPort = %d, want 7899", st.SuggestedParallelPort)
	}
	if !st.ExternalSysProxy || st.ExternalSysProxyServer != "127.0.0.1:7897" {
		t.Fatalf("unexpected ExternalSysProxy: %+v", st)
	}
	if len(st.ExternalKernels) != 2 || st.ExternalKernels[0] != "clash-verge.exe" || st.ExternalKernels[1] != "verge-mihomo.exe" {
		t.Fatalf("unexpected ExternalKernels: %v", st.ExternalKernels)
	}
	if !st.HasWintunAdapter {
		t.Fatal("expected HasWintunAdapter=true")
	}
	if !st.ConflictDetected {
		t.Fatal("expected ConflictDetected=true")
	}
	if st.RecommendedMode != ModeParallelTrial {
		t.Fatalf("RecommendedMode = %q, want %q", st.RecommendedMode, ModeParallelTrial)
	}
	if !strings.Contains(st.Summary, "7899") || !strings.Contains(st.Summary, "verge-mihomo.exe") {
		t.Fatalf("expected summary to reference port 7899 and kernel name, got %q", st.Summary)
	}
}

func TestDetectAdapterKeywords(t *testing.T) {
	for _, name := range []string{"Meta", "Wintun Userspace Tunnel", "clash-tun", "mihomo0"} {
		st := Detect(DetectOptions{
			PortChecker:    func(int) bool { return false },
			ProcessLister:  func() ([]ProcessInfo, error) { return nil, nil },
			AdapterLister:  func() ([]string, error) { return []string{name}, nil },
			SysProxyReader: func() (bool, string, error) { return false, "", nil },
		})
		if !st.HasWintunAdapter || !st.ConflictDetected || st.RecommendedMode != ModeParallelTrial {
			t.Fatalf("adapter %q not detected properly: %+v", name, st)
		}
	}
}

func TestDetectRealReadOnlySmoke(t *testing.T) {
	// Pure read-only check must never panic or error out on host environment.
	st := Detect(DetectOptions{})
	if st.DefaultPort != DefaultMixedPort {
		t.Fatalf("DefaultPort = %d, want %d", st.DefaultPort, DefaultMixedPort)
	}
	if st.RecommendedMode != ModeExclusive && st.RecommendedMode != ModeParallelTrial {
		t.Fatalf("invalid RecommendedMode: %q", st.RecommendedMode)
	}
	if st.Summary == "" {
		t.Fatal("expected non-empty summary")
	}
}

func TestDetectAutoConfigURLPACConflict(t *testing.T) {
	st := Detect(DetectOptions{
		DefaultPort:   7897,
		PortChecker:   func(int) bool { return false },
		ProcessLister: func() ([]ProcessInfo, error) { return nil, nil },
		AdapterLister: func() ([]string, error) { return nil, nil },
		SysProxyReader: func() (bool, string, error) {
			return false, "", nil
		},
		AutoConfigURLReader: func() (string, error) {
			return "http://pac.example.com/proxy.pac", nil
		},
	})
	if !st.ExternalSysProxy || st.ExternalAutoConfigURL != "http://pac.example.com/proxy.pac" {
		t.Fatalf("expected PAC conflict detected, got %+v", st)
	}
	if !st.ConflictDetected || st.RecommendedMode != ModeParallelTrial {
		t.Fatalf("expected parallel_trial conflict for PAC, got %+v", st)
	}
	if !strings.Contains(st.Summary, "pac.example.com") {
		t.Fatalf("expected summary to mention PAC URL, got %q", st.Summary)
	}
}
