package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"starline/internal/kernel"
	"starline/internal/redact"
	"starline/internal/svcproto"
	"starline/internal/updater"
)

const (
	defaultServiceInstallHint = "以管理员身份运行 starline-svc.exe install 安装特权服务以启用 TUN 增强模式"
	codeServiceUnavailable    = "service_unavailable"
	codeTUNConflict           = "tun_conflict"
	codeTUNPreflightFailed    = "tun_preflight_failed"
	tunConflictMessage        = "检测到其他代理客户端、活动 TUN 网卡或外部系统代理。请先退出旧客户端并检查系统代理和 PAC 设置，再开启 TUN。"
)

type tunRequestBody struct {
	Enabled *bool `json:"enabled"`
	Force   bool  `json:"force"`
}

type tunConflictResponse struct {
	OK               bool     `json:"ok"`
	TUNEnabled       bool     `json:"tun_enabled"`
	Error            string   `json:"error"`
	Code             string   `json:"code"`
	ExternalKernels  []string `json:"external_kernels"`
	ExternalSysProxy bool     `json:"external_sysproxy,omitempty"`
	HasWintunAdapter bool     `json:"has_wintun_adapter,omitempty"`
}

// KernelUpgrader executes a signed kernel upgrade by locked semver version string only.
type KernelUpgrader interface {
	UpgradeKernel(ctx context.Context, version string) (kernel.ServiceUpgradeResult, error)
}

// UWPExempter manages Windows UWP loopback exemptions via the privileged service.
type UWPExempter interface {
	UWPExempt(ctx context.Context, packageFamily string, enable bool) (kernel.ServiceUWPExemptResult, error)
}

type tunStatusReader interface {
	TUNEnabled() bool
}

func (s *Server) setServiceAvailable(available bool) {
	if s.setServiceAvailableFn != nil {
		s.setServiceAvailableFn(available)
		return
	}
	s.serviceAvailMu.Lock()
	s.serviceAvailSet = true
	s.serviceAvailable = available
	s.serviceAvailMu.Unlock()
}

const portableServiceHint = "便携版不连接 Windows 增强服务。使用 TUN 请改用星轨安装版。"

func writePortableServiceError(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "code": "portable_mode", "error": portableServiceHint})
}

func (s *Server) requireServiceMode(next http.HandlerFunc) http.HandlerFunc {
	if !s.portable {
		return next
	}
	return func(w http.ResponseWriter, _ *http.Request) { writePortableServiceError(w) }
}

func (s *Server) isServiceAvailable() bool {
	if s.portable {
		return false
	}
	if s.serviceAvailableFn != nil {
		return s.serviceAvailableFn()
	}
	s.serviceAvailMu.RLock()
	set := s.serviceAvailSet
	val := s.serviceAvailable
	s.serviceAvailMu.RUnlock()
	if set {
		return val
	}
	if s.kernel == nil {
		return false
	}
	return s.kernel.Mode() == "service" || s.kernel.Capabilities().ManageTUN
}

func (s *Server) kernelTUNEnabled() bool {
	if s.kernel == nil {
		return false
	}
	if r, ok := s.kernel.(tunStatusReader); ok {
		return r.TUNEnabled()
	}
	return false
}

func (s *Server) resolveKernelUpgrader() KernelUpgrader {
	if s.kernelUpgrader != nil {
		return s.kernelUpgrader
	}
	if u, ok := s.kernel.(KernelUpgrader); ok {
		return u
	}
	return nil
}

func (s *Server) resolveUWPExempter() UWPExempter {
	if s.uwpExempter != nil {
		return s.uwpExempter
	}
	if e, ok := s.kernel.(UWPExempter); ok {
		return e
	}
	return nil
}

func (s *Server) buildServiceStatusResponse(ctx context.Context) ServiceStatusResponse {
	mode := "none"
	if s.kernel != nil {
		if m := strings.TrimSpace(s.kernel.Mode()); m != "" {
			mode = m
		}
	}

	if s.portable {
		return ServiceStatusResponse{State: "portable", Mode: mode, InstallHint: portableServiceHint}
	}

	var resp ServiceStatusResponse
	available := s.isServiceAvailable()
	if !available || s.kernel == nil {
		resp = ServiceStatusResponse{
			Available:   false,
			Connected:   false,
			State:       "not_installed",
			TUNEnabled:  false,
			Mode:        mode,
			InstallHint: defaultServiceInstallHint,
		}
		if s.kernel != nil {
			cctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
			st, err := s.kernel.Status(cctx)
			cancel()
			if err == nil {
				resp.KernelVersion = st.Version
			}
		}
	} else {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		st, err := s.kernel.Status(cctx)
		cancel()

		state := strings.TrimSpace(st.State)
		connected := st.Connected
		if err != nil {
			connected = false
			if state == "" {
				state = "disconnected"
			}
		}
		if state == "" {
			state = kernel.StateStopped
		}

		resp = ServiceStatusResponse{
			Available:     true,
			Connected:     connected,
			State:         state,
			TUNEnabled:    s.kernelTUNEnabled(),
			KernelVersion: st.Version,
			Mode:          mode,
		}
	}

	if s.serviceInstaller != nil {
		info := s.serviceInstaller.BinaryStatus(s.dataDir)
		resp.SvcExeFound = info.SvcExeFound
		resp.KernelExeFound = info.KernelExeFound
		resp.CanOneClickInstall = info.CanOneClickInstall
		resp.InstalledSvcPath = info.InstalledSvcPath
		resp.StagedHash = info.StagedHash
		resp.InstalledHash = info.InstalledHash
		resp.NeedsUpgrade = info.NeedsUpgrade
	}
	s.enrichServiceStatus(&resp)
	return resp
}

// GET /api/service/status
// Always returns HTTP 200 (never 500) so portable or service-less setups render cleanly.
func (s *Server) handleServiceStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildServiceStatusResponse(r.Context()))
}

// checkTUNTransition runs under tunMu. Always refresh the service PID and
// current TUN state before taking over, even when a prior PID was cached.
// Disabling must remain possible when the status probe or OS checks fail.
func (s *Server) checkTUNTransition(ctx context.Context, enabled, force bool) (bool, *tunConflictResponse) {
	prev := s.kernelTUNEnabled()
	if s.kernel == nil || !s.kernel.Capabilities().ManageTUN || (enabled && !s.isServiceAvailable()) {
		return prev, &tunConflictResponse{TUNEnabled: prev, Code: codeServiceUnavailable, Error: "privileged service is not installed or unavailable"}
	}
	if !enabled {
		return prev, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	st, err := s.kernel.Status(cctx)
	cancel()
	prev = s.kernelTUNEnabled()
	if err != nil || st.State != kernel.StateRunning || !st.Connected {
		return prev, &tunConflictResponse{TUNEnabled: prev, Code: codeServiceUnavailable, Error: "connect the privileged service and start the kernel before enabling TUN"}
	}
	// After an unverified rollback the service conservatively exposes TUN as
	// enabled so the user can release it. Never report a successful no-op in
	// that state or use it to authorize another automatic takeover.
	if prev && st.LastError != "" {
		return prev, &tunConflictResponse{TUNEnabled: true, Code: codeTUNPreflightFailed, Error: "TUN may already be active; release it before retrying"}
	}
	if prev {
		return prev, nil
	}
	opts := s.coexistenceOptions()
	opts.TUNPreflight = true
	co := currentCoexistDetector()(opts)
	if co.ChecksIncomplete {
		return prev, &tunConflictResponse{Code: codeTUNPreflightFailed, Error: "could not verify local proxy, process or adapter state; retry before enabling TUN"}
	}
	if force {
		return prev, nil
	}
	if len(co.ExternalKernels) > 0 || co.HasWintunAdapter || co.ExternalSysProxy {
		return prev, &tunConflictResponse{
			Code:             codeTUNConflict,
			Error:            tunConflictMessage,
			ExternalKernels:  append([]string{}, co.ExternalKernels...),
			ExternalSysProxy: co.ExternalSysProxy,
			HasWintunAdapter: co.HasWintunAdapter,
		}
	}
	return prev, nil
}

// POST /api/tun
func (s *Server) handleSetTUN(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req tunRequestBody
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeJSON(w, http.StatusBadRequest, TUNResponse{
			OK:    false,
			Error: "invalid JSON request body",
			Code:  "invalid_request",
		})
		return
	}
	if req.Enabled == nil {
		writeJSON(w, http.StatusBadRequest, TUNResponse{
			OK:    false,
			Error: "enabled boolean field is required",
			Code:  "invalid_request",
		})
		return
	}
	enabled := *req.Enabled
	ctx := r.Context()
	s.tunMu.Lock()
	defer s.tunMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	prev, blocked := s.checkTUNTransition(ctx, enabled, req.Force)
	if blocked != nil {
		s.writeAudit(ctx, r, "tun_toggle", "tun", map[string]any{"tun_enabled": prev}, map[string]any{
			"tun_enabled": enabled, "external_kernels": blocked.ExternalKernels,
			"has_wintun_adapter": blocked.HasWintunAdapter, "external_sysproxy": blocked.ExternalSysProxy,
		}, "err", started, blocked.Code)
		writeJSON(w, http.StatusConflict, blocked)
		return
	}
	if enabled && prev {
		writeJSON(w, http.StatusOK, TUNResponse{OK: true, TUNEnabled: true})
		return
	}

	if err := s.kernel.SetTUN(ctx, enabled); err != nil {
		s.writeAudit(ctx, r, "tun_toggle", "tun", map[string]any{"tun_enabled": prev}, map[string]any{"tun_enabled": enabled}, "err", started, err.Error())
		if errors.Is(err, kernel.ErrUnsupported) {
			writeJSON(w, http.StatusConflict, TUNResponse{
				OK:         false,
				TUNEnabled: prev,
				Error:      "privileged service does not support TUN control",
				Code:       codeServiceUnavailable,
			})
			return
		}
		writeJSON(w, http.StatusInternalServerError, TUNResponse{
			OK:         false,
			TUNEnabled: s.kernelTUNEnabled(),
			Error:      redact.Text(err.Error()),
			Code:       "tun_error",
		})
		return
	}

	s.refreshCollectorsFromKernel(ctx)
	actual := enabled
	if _, ok := s.kernel.(tunStatusReader); ok {
		actual = s.kernelTUNEnabled()
	}
	s.writeAudit(ctx, r, "tun_toggle", "tun", map[string]any{"tun_enabled": prev}, map[string]any{"tun_enabled": actual}, "ok", started, "")
	writeJSON(w, http.StatusOK, TUNResponse{
		OK:         true,
		TUNEnabled: actual,
	})
}

// POST /api/kernel/upgrade
// Strictly accepts a safe semver version string and confirm=true; URLs and paths are rejected.
func (s *Server) handleKernelUpgrade(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req KernelUpgradeRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeJSON(w, http.StatusBadRequest, KernelUpgradeResponse{
			OK:    false,
			Error: "invalid JSON request body",
			Code:  "invalid_request",
		})
		return
	}
	if !req.Confirm {
		writeJSON(w, http.StatusBadRequest, KernelUpgradeResponse{
			OK:    false,
			Error: "kernel upgrade requires explicit confirm=true",
			Code:  "confirm_required",
		})
		return
	}

	version := strings.TrimSpace(req.Version)
	if err := svcproto.ValidateSemver(version); err != nil {
		writeJSON(w, http.StatusBadRequest, KernelUpgradeResponse{
			OK:    false,
			Error: "invalid version: must be a safe semver string (no URL or path)",
			Code:  "invalid_version",
		})
		return
	}
	if err := updater.ValidateVersion(version); err != nil {
		writeJSON(w, http.StatusBadRequest, KernelUpgradeResponse{
			OK:    false,
			Error: "invalid version: must be a safe semver string (no URL or path)",
			Code:  "invalid_version",
		})
		return
	}

	ctx := r.Context()
	upgrader := s.resolveKernelUpgrader()
	if !s.isServiceAvailable() || upgrader == nil {
		errMsg := "privileged service or signed kernel upgrader is unavailable"
		s.writeAudit(ctx, r, "kernel.upgrade", version, nil, nil, "err", started, errMsg)
		writeJSON(w, http.StatusConflict, KernelUpgradeResponse{
			OK:      false,
			Version: version,
			Error:   errMsg,
			Code:    codeServiceUnavailable,
		})
		return
	}

	res, err := upgrader.UpgradeKernel(ctx, version)
	if err != nil {
		s.writeAudit(ctx, r, "kernel.upgrade", version, nil, nil, "err", started, err.Error())
		if errors.Is(err, kernel.ErrUnsupported) {
			writeJSON(w, http.StatusConflict, KernelUpgradeResponse{
				OK:      false,
				Version: version,
				Error:   redact.Text(err.Error()),
				Code:    codeServiceUnavailable,
			})
			return
		}
		if errors.Is(err, updater.ErrInvalidSignature) ||
			errors.Is(err, updater.ErrSHA256Mismatch) ||
			errors.Is(err, updater.ErrSizeMismatch) ||
			errors.Is(err, updater.ErrInvalidManifest) ||
			errors.Is(err, updater.ErrInvalidVersion) ||
			errors.Is(err, updater.ErrVersionMismatch) {
			writeJSON(w, http.StatusUnprocessableEntity, KernelUpgradeResponse{
				OK:      false,
				Version: version,
				Error:   redact.Text(err.Error()),
				Code:    "verification_failed",
			})
			return
		}
		writeJSON(w, http.StatusInternalServerError, KernelUpgradeResponse{
			OK:      false,
			Version: version,
			Error:   redact.Text(err.Error()),
			Code:    "upgrade_failed",
		})
		return
	}

	outVersion := strings.TrimSpace(res.Version)
	if outVersion == "" {
		outVersion = version
	}
	s.writeAudit(ctx, r, "kernel.upgrade", outVersion, map[string]any{"previous_version": res.PreviousVersion}, map[string]any{"version": outVersion, "applied": res.Applied}, "ok", started, "")
	writeJSON(w, http.StatusOK, KernelUpgradeResponse{
		OK:      res.Applied,
		Version: outVersion,
	})
}

// POST /api/uwp/exempt
func (s *Server) handleUWPExempt(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req UWPExemptRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeJSON(w, http.StatusBadRequest, UWPExemptResponse{
			OK:    false,
			Error: "invalid JSON request body",
			Code:  "invalid_request",
		})
		return
	}

	pkg := strings.TrimSpace(req.PackageFamily)
	if pkg != "" {
		if err := svcproto.ValidatePackageFamilyName(pkg); err != nil {
			writeJSON(w, http.StatusBadRequest, UWPExemptResponse{
				OK:    false,
				Error: redact.Text(err.Error()),
				Code:  "invalid_package_family",
			})
			return
		}
	}
	enable := true
	if req.Enable != nil {
		enable = *req.Enable
	}

	ctx := r.Context()
	exempter := s.resolveUWPExempter()
	if !s.isServiceAvailable() || exempter == nil {
		errMsg := "privileged service is not installed or unavailable"
		s.writeAudit(ctx, r, "uwp.exempt", pkg, nil, map[string]any{"enable": enable}, "err", started, errMsg)
		writeJSON(w, http.StatusConflict, UWPExemptResponse{
			OK:    false,
			Error: errMsg,
			Code:  codeServiceUnavailable,
		})
		return
	}

	res, err := exempter.UWPExempt(ctx, pkg, enable)
	if err != nil {
		s.writeAudit(ctx, r, "uwp.exempt", pkg, nil, map[string]any{"enable": enable}, "err", started, err.Error())
		if errors.Is(err, kernel.ErrUnsupported) {
			writeJSON(w, http.StatusConflict, UWPExemptResponse{
				OK:    false,
				Error: redact.Text(err.Error()),
				Code:  codeServiceUnavailable,
			})
			return
		}
		writeJSON(w, http.StatusInternalServerError, UWPExemptResponse{
			OK:    false,
			Error: redact.Text(err.Error()),
			Code:  "uwp_exempt_failed",
		})
		return
	}

	s.writeAudit(ctx, r, "uwp.exempt", res.PackageFamily, nil, map[string]any{"enabled": res.Enabled}, "ok", started, "")
	writeJSON(w, http.StatusOK, UWPExemptResponse{
		OK:      true,
		Message: redact.Text(res.Message),
	})
}
