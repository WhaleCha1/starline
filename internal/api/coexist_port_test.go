package api

import (
	"testing"

	"starline/internal/coexist"
)

func TestCoexistenceUsesConfiguredMixedPort(t *testing.T) {
	t.Cleanup(setCoexistDetectorForTest(func(opts coexist.DetectOptions) coexist.Status {
		return coexist.Status{DefaultPort: opts.DefaultPort}
	}))
	s := &Server{kernel: &fakeServiceKernel{}}
	if got, want := s.detectCoexistence().DefaultPort, s.kernel.MixedPort(); got != want {
		t.Fatalf("checked port %d, want configured port %d", got, want)
	}
}
