//go:build windows

package coexist

import (
	"net"
	"os"
	"testing"
)

func TestManagedListenerOwnership(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	opts := DetectOptions{
		DefaultPort:         ln.Addr().(*net.TCPAddr).Port,
		ManagedPID:          os.Getpid(),
		ProcessLister:       func() ([]ProcessInfo, error) { return nil, nil },
		AdapterLister:       func() ([]string, error) { return nil, nil },
		SysProxyReader:      func() (bool, string, error) { return false, "", nil },
		AutoConfigURLReader: func() (string, error) { return "", nil },
	}
	if st := Detect(opts); st.PortInUse || st.ConflictDetected {
		t.Fatalf("owned listener: %+v", st)
	}
	opts.SysProxyReader = func() (bool, string, error) { return true, "proxy.example:8888", nil }
	if st := Detect(opts); st.PortInUse || !st.ExternalSysProxy || !st.ConflictDetected {
		t.Fatalf("external proxy must still be reported: %+v", st)
	}
	opts.ManagedPID++
	if st := Detect(opts); !st.PortInUse || !st.ConflictDetected {
		t.Fatalf("foreign listener: %+v", st)
	}
}

func TestManagedListenerIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer ln.Close()
	if !managedListener(ln.Addr().(*net.TCPAddr).Port, os.Getpid()) {
		t.Fatal("failed to identify owned IPv6 listener")
	}
}
