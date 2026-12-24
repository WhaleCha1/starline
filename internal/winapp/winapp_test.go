package winapp

import (
	"strings"
	"testing"
)

func TestExtractPort(t *testing.T) {
	cases := []struct {
		addr string
		def  int
		want int
	}{
		{"127.0.0.1:9099", 8080, 9099},
		{"http://127.0.0.1:9100", 9099, 9100},
		{"[::1]:9200", 9099, 9200},
		{":9300", 9099, 9300},
		{"9400", 9099, 9400},
		{"", 9099, 9099},
		{"invalid", 9099, 9099},
		{"127.0.0.1:99999", 9099, 9099},
	}
	for _, tc := range cases {
		if got := ExtractPort(tc.addr, tc.def); got != tc.want {
			t.Errorf("ExtractPort(%q, %d) = %d, want %d", tc.addr, tc.def, got, tc.want)
		}
	}
}

func TestMutexNameIsPortIndependent(t *testing.T) {
	name := MutexName()
	if !strings.Contains(name, "starline-singleton") {
		t.Fatalf("unexpected MutexName() = %q", name)
	}
	// Calling repeatedly must return the same deterministic name.
	if MutexName() != name {
		t.Fatalf("MutexName() is not deterministic: %q vs %q", name, MutexName())
	}
}

func TestSingleInstanceMutex(t *testing.T) {
	release, already, err := AcquireSingleInstance()
	if err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	if already {
		t.Fatalf("expected first acquire to succeed, got alreadyRunning=true")
	}
	if release == nil {
		t.Fatalf("expected non-nil release func")
	}

	release2, already2, err := AcquireSingleInstance()
	if err != nil {
		release()
		t.Fatalf("second acquire failed: %v", err)
	}
	if !already2 {
		if release2 != nil {
			release2()
		}
		release()
		t.Fatalf("expected second acquire to report alreadyRunning=true")
	}

	release()
	// Releasing twice must be safe.
	release()

	release3, already3, err := AcquireSingleInstance()
	if err != nil {
		t.Fatalf("third acquire after release failed: %v", err)
	}
	if already3 {
		t.Fatalf("expected acquire after release to succeed")
	}
	if release3 != nil {
		release3()
	}
}
