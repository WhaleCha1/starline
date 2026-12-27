package api

import (
	"context"
	"net/http"
	"time"
)

type networkRecovery struct {
	OK          bool   `json:"ok"`
	SystemProxy string `json:"system_proxy"`
	TUN         string `json:"tun"`
}

// Release only this instance's takeover. Never stop another client, reset the
// TCP/IP stack, rewrite DNS, or change the user's startup preferences.
func (s *Server) handleNetworkRecover(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req ServiceConfirmRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil || !req.Confirm {
		writeError(w, http.StatusBadRequest, "network recovery requires confirm=true")
		return
	}
	s.tunMu.Lock()
	defer s.tunMu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	// A browser disconnect in the middle of recovery must not skip the other step.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
	defer cancel()
	res := networkRecovery{SystemProxy: "unchanged", TUN: "not_managed"}
	if s.sysProxy != nil {
		restored, err := s.sysProxy.RecoverIfDirty()
		if err != nil {
			res.SystemProxy = "failed"
		} else if restored {
			res.SystemProxy = "restored"
		}
		if st, err := s.sysProxy.Status(); err == nil {
			s.publishProxyState("recover", st)
			if st.Dirty {
				res.SystemProxy = "failed"
			}
		} else {
			res.SystemProxy = "failed"
		}
	}
	if !s.portable && s.kernel != nil && s.kernel.Capabilities().ManageTUN {
		res.TUN = s.releaseTUN(ctx)
	}
	res.OK = res.SystemProxy != "failed" && res.TUN != "failed"
	result := "ok"
	if !res.OK {
		result = "err"
	}
	s.writeAudit(ctx, r, "network.recover", "network", nil, res, result, started, "")
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) releaseTUN(ctx context.Context) string {
	if _, ok := s.kernel.(tunStatusReader); !ok {
		return "failed"
	}
	statusCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_, err := s.kernel.Status(statusCtx)
	cancel()
	if err == nil && !s.kernelTUNEnabled() {
		return "already_off"
	}
	// Even if status failed, a disable is safe on our own service. Never infer
	// success from a stale local flag when IPC or the controller is unavailable.
	if err := s.kernel.SetTUN(ctx, false); err != nil {
		return "failed"
	}
	if _, err := s.kernel.Status(ctx); err != nil || s.kernelTUNEnabled() {
		return "failed"
	}
	s.refreshCollectorsFromKernel(ctx)
	return "disabled"
}
