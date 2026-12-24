package api

import (
	"net/http"
	"sync"

	"starline/internal/coexist"
	"starline/internal/kernel"
)

type kernelPIDReader interface {
	PID() int
}

var (
	_ kernelPIDReader = (*kernel.ManagedMihomoAdapter)(nil)
	_ kernelPIDReader = (*kernel.ServiceMihomoAdapter)(nil)
)

var (
	coexistDetectMu sync.RWMutex
	coexistDetectFn = coexist.Detect
)

func currentCoexistDetector() func(coexist.DetectOptions) coexist.Status {
	coexistDetectMu.RLock()
	defer coexistDetectMu.RUnlock()
	if coexistDetectFn == nil {
		return coexist.Detect
	}
	return coexistDetectFn
}

func setCoexistDetectorForTest(fn func(coexist.DetectOptions) coexist.Status) func() {
	coexistDetectMu.Lock()
	prev := coexistDetectFn
	if fn == nil {
		coexistDetectFn = coexist.Detect
	} else {
		coexistDetectFn = fn
	}
	coexistDetectMu.Unlock()
	return func() {
		coexistDetectMu.Lock()
		coexistDetectFn = prev
		coexistDetectMu.Unlock()
	}
}

func (s *Server) managedKernelPID() int {
	if s.kernel == nil {
		return 0
	}
	if r, ok := s.kernel.(kernelPIDReader); ok {
		return r.PID()
	}
	return 0
}

func (s *Server) detectCoexistence() coexist.Status {
	managedPID := s.managedKernelPID()
	opts := coexist.DetectOptions{
		DefaultPort: coexist.DefaultMixedPort,
		ManagedPID:  managedPID,
	}
	ownsSysProxy := false
	if s.sysProxy != nil {
		st, err := s.sysProxy.Status()
		var enabled bool
		var server string
		if err == nil {
			enabled = st.Enabled
			server = st.Server
			ownsSysProxy = st.Dirty
		}
		opts.SysProxyReader = func() (bool, string, error) {
			return enabled, server, err
		}
	}
	// Only treat the configured port as Starline's own proxy when Starline
	// actually supervises a running kernel or owns the system proxy snapshot.
	if managedPID > 0 || ownsSysProxy {
		opts.ExpectedProxyServer = s.expectedProxyServer()
	}
	return currentCoexistDetector()(opts)
}

// GET /api/coexistence/status
func (s *Server) handleCoexistenceStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.detectCoexistence())
}
