package api

import (
	"context"
	"net/http"
	"time"

	"starline/internal/kernel"
	"starline/internal/store"
)

// The setup and maintenance report deliberately excludes source URLs, names,
// YAML, node lists, OS proxy addresses and unstructured upstream errors.
type doctorProfile struct {
	ID                string   `json:"id"`
	Kind              string   `json:"kind"`
	Active            bool     `json:"active"`
	HasContent        bool     `json:"has_content"`
	HasError          bool     `json:"has_error"`
	UpdateIntervalMin int      `json:"update_interval_min"`
	Issues            []string `json:"issues"`
}

type doctorReport struct {
	KernelSetup          kernelSetupReport `json:"kernel_setup"`
	RecentServiceChanges []string          `json:"recent_service_changes"`
	Profiles             []doctorProfile   `json:"profiles"`
	KernelMode           string            `json:"kernel_mode"`
	KernelState          string            `json:"kernel_state"`
	Connected            bool              `json:"connected"`
	MixedPort            int               `json:"mixed_port,omitempty"`
	SystemProxy          string            `json:"system_proxy"`
	NextStep             string            `json:"next_step"`
}

func summarizeProfile(p store.ProfileSummary, now time.Time) doctorProfile {
	v := doctorProfile{ID: p.ID, Kind: p.Kind, Active: p.Active, HasContent: p.HasContent, HasError: p.LastError != "", UpdateIntervalMin: p.UpdateIntervalMin, Issues: []string{}}
	if !p.HasContent {
		v.Issues = append(v.Issues, "missing_content")
	}
	if v.HasError {
		v.Issues = append(v.Issues, "profile_error")
	}
	if p.Kind == store.ProfileKindRemote {
		if !p.ExpireAt.IsZero() {
			if !p.ExpireAt.After(now) {
				v.Issues = append(v.Issues, "expired")
			} else if p.ExpireAt.Sub(now) <= 7*24*time.Hour {
				v.Issues = append(v.Issues, "expires_within_week")
			}
		}
		if p.TotalBytes > 0 && p.UploadBytes >= p.TotalBytes-p.DownloadBytes {
			v.Issues = append(v.Issues, "quota_exhausted")
		}
	}
	return v
}

func (s *Server) proxyOwnership() string {
	if s.sysProxy == nil {
		return "unknown"
	}
	st, err := s.sysProxy.Status()
	switch {
	case err != nil || !st.Supported:
		return "unknown"
	case st.Owned:
		return "owned"
	case st.Dirty:
		return "changed"
	case st.AutoConfigURL != "":
		return "pac"
	case st.Enabled:
		return "other"
	default:
		return "off"
	}
}

func (d doctorReport) next() string {
	if d.KernelMode == "external" {
		return "inspect_external"
	}
	if d.KernelMode == "" {
		return "inspect_kernel"
	}
	if d.KernelState == kernel.StateStarting {
		return "wait_for_kernel"
	}
	switch d.KernelSetup.State {
	case "missing":
		return "install_kernel"
	case "repair_service":
		return "repair_service"
	case "custom_missing":
		return "check_kernel_path"
	case "unknown", "unsupported":
		return "inspect_kernel"
	}
	if len(d.Profiles) == 0 {
		return "choose_source"
	}
	for _, p := range d.Profiles {
		if !p.Active {
			continue
		}
		if !p.HasContent || len(p.Issues) > 0 {
			return "review_profile"
		}
		if d.KernelState == kernel.StateStopped {
			return "start_kernel"
		}
		if !d.Connected || d.KernelState != kernel.StateRunning {
			return "inspect_kernel"
		}
		return "verify_traffic"
	}
	return "review_candidates"
}

func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, 503, "store not configured")
		return
	}
	rows, err := s.store.ListProfileSummaries(r.Context())
	if err != nil {
		writeError(w, 500, "cannot inspect profiles")
		return
	}
	d := doctorReport{KernelSetup: s.setupDefaults(), RecentServiceChanges: []string{}, Profiles: make([]doctorProfile, 0, len(rows)), SystemProxy: s.proxyOwnership()}
	now := time.Now()
	for _, row := range rows {
		d.Profiles = append(d.Profiles, summarizeProfile(row, now))
		if row.Active {
			d.RecentServiceChanges = s.recentServiceChanges(r.Context(), row.ID, now)
		}
	}
	if s.kernel != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		st, err := s.kernel.Status(ctx)
		d.KernelMode, d.KernelState = st.Mode, st.State
		d.KernelSetup = s.describeKernelSetup(st, err)
		if err != nil {
			d.KernelState = "unknown"
		}
		d.Connected = err == nil && st.Connected
		if d.Connected {
			d.MixedPort = st.MixedPort
		}
	}
	d.NextStep = d.next()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, d)
}
