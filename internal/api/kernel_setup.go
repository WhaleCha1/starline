package api

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"runtime"
	"time"

	"starline/internal/coreinstall"
	"starline/internal/kernel"
)

type coreInstaller func(context.Context, string, io.Reader) error

func platformInstaller() coreInstaller {
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		return coreinstall.Install
	}
	return nil
}

type kernelSetupReport struct {
	State        string `json:"state"`
	Mode         string `json:"mode"`
	Portable     bool   `json:"portable"`
	CanInstall   bool   `json:"can_install"`
	Version      string `json:"version"`
	ArchiveBytes int64  `json:"archive_bytes"`
	ArchiveName  string `json:"archive_name"`
	SHA256       string `json:"sha256"`
	DownloadURL  string `json:"download_url"`
}

func (s *Server) setupDefaults() kernelSetupReport {
	return kernelSetupReport{State: "unknown", Portable: s.portable, Version: coreinstall.Version, ArchiveBytes: coreinstall.MaxArchiveBytes, ArchiveName: coreinstall.ArchiveName, SHA256: coreinstall.SHA256, DownloadURL: coreinstall.DownloadURL}
}

// Ready describes the binary, not network connectivity or proxy ownership.
func (s *Server) describeKernelSetup(st kernel.Status, statusErr error) kernelSetupReport {
	d := s.setupDefaults()
	d.Mode = st.Mode
	switch {
	case st.Mode == "external":
		d.State = "external"
		return d
	case statusErr != nil || (st.Mode != "managed" && st.Mode != "service"):
		return d
	case st.State == kernel.StateRunning && st.Connected:
		d.State = "ready"
		return d
	case st.State != kernel.StateStopped || st.Connected:
		return d
	}
	known := true
	if st.Mode == "service" {
		if s.portable {
			return d
		}
		known = false
		if observer, ok := s.kernel.(interface{ ServiceCoreAvailable() (bool, bool) }); ok {
			var available bool
			available, known = observer.ServiceCoreAvailable()
			if known && available {
				d.State = "ready"
				return d
			}
		}
	}
	switch {
	case kernel.ResolveExePath(s.mihomoExePath, s.dataDir) != "":
		d.State = "ready"
		if st.Mode == "service" {
			d.State = "repair_service"
		}
	case s.mihomoExePath != "":
		d.State = "custom_missing"
	case s.installCore == nil:
		d.State = "unsupported"
	case filepath.IsAbs(s.dataDir):
		// Older stopped helpers cannot attest to their binary. Staging the
		// pinned user copy is still safe and requires a separate repair action.
		d.CanInstall = true
		if known {
			d.State = "missing"
		}
	}
	return d
}

func (s *Server) kernelSetup(ctx context.Context) kernelSetupReport {
	if s.kernel == nil {
		return s.setupDefaults()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	st, err := s.kernel.Status(ctx)
	return s.describeKernelSetup(st, err)
}

func (s *Server) handleKernelSetup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, s.kernelSetup(r.Context()))
}

func (s *Server) handleKernelInstall(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	fail := func(status int, code string) {
		s.writeAudit(r.Context(), r, "kernel.install", "mihomo", nil, nil, "err", started, code)
		writeJSON(w, status, map[string]string{"error": code, "code": code})
	}
	if r.URL.RawQuery != "" {
		fail(400, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	controller := http.NewResponseController(w)
	if err := controller.SetReadDeadline(started.Add(3 * time.Minute)); err == nil {
		defer controller.SetReadDeadline(time.Time{})
	}
	var archive io.Reader
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		fail(400, "invalid_request")
		return
	}
	switch mediaType {
	case "application/json":
		var req *struct{}
		if decodeJSONBody(w, r, 1024, &req, true) != nil || req == nil {
			fail(400, "invalid_request")
			return
		}
	case "application/zip":
		if r.ContentLength == 0 || r.ContentLength > coreinstall.MaxArchiveBytes {
			fail(400, "invalid_archive")
			return
		}
		archive = http.MaxBytesReader(w, r.Body, coreinstall.MaxArchiveBytes)
	default:
		fail(415, "invalid_request")
		return
	}
	if !s.installMu.TryLock() {
		fail(409, "install_in_progress")
		return
	}
	defer s.installMu.Unlock()
	d := s.kernelSetup(ctx)
	if !d.CanInstall {
		if d.State == "ready" {
			fail(409, "already_installed")
		} else {
			fail(409, "install_unavailable")
		}
		return
	}
	if err := s.installCore(ctx, s.dataDir, archive); err != nil {
		switch {
		case errors.Is(err, coreinstall.ErrInvalidArchive):
			fail(400, "invalid_archive")
		case errors.Is(err, coreinstall.ErrDownload):
			fail(502, "download_failed")
		case errors.Is(err, coreinstall.ErrAlreadyInstalled):
			fail(409, "already_installed")
		case errors.Is(err, coreinstall.ErrUnsafePath):
			fail(409, "unsafe_path")
		case errors.Is(err, coreinstall.ErrUnsupported):
			fail(409, "install_unavailable")
		default:
			fail(500, "install_failed")
		}
		return
	}
	s.writeAudit(r.Context(), r, "kernel.install", "mihomo", nil, coreinstall.Version, "ok", started, "")
	s.handleKernelSetup(w, r)
}
