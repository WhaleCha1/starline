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

