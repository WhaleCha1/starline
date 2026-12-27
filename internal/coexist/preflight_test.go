package coexist

import (
	"errors"
	"net"
	"testing"
)

func TestActiveAdaptersForTUNPreflight(t *testing.T) {
	names := activeAdapterNames([]net.Interface{
		{Name: "Meta 1"},
		{Name: "Ethernet", Flags: net.FlagUp},
		{Name: "Meta", Flags: net.FlagUp | net.FlagRunning},
	})
	if len(names) != 2 || names[0] != "Ethernet" || names[1] != "Meta" {
		t.Fatalf("operational adapters = %v", names)
	}
}

func TestTUNPreflightLocalChecks(t *testing.T) {
	denied := errors.New("access denied")
	for _, failed := range []string{"", "process", "adapter", "proxy", "PAC"} {
		t.Run("failed_"+failed, func(t *testing.T) {
			check := func(name string) error {
				if name == failed {
					return denied
				}
				return nil
			}
			opts := DetectOptions{
				TUNPreflight: true,
				PortChecker:  func(int) bool { t.Fatal("TUN check must not probe ports"); return false },
				ProcessLister: func() ([]ProcessInfo, error) {
					return []ProcessInfo{{Name: "clash-verge-service.exe", PID: 42}}, check("process")
				},
				AdapterLister:       func() ([]string, error) { return nil, check("adapter") },
				SysProxyReader:      func() (bool, string, error) { return false, "", check("proxy") },
				AutoConfigURLReader: func() (string, error) { return "", check("PAC") },
			}
			st := Detect(opts)
			if st.ChecksIncomplete != (failed != "") || st.ConflictDetected || (failed != "" && st.RecommendedMode == ModeExclusive) {
				t.Fatalf("failed check %q yielded %+v", failed, st)
			}
		})
	}
}
