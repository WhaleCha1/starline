package api

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"starline/internal/kernel"
	"starline/internal/store"
)

func TestDoctorSetupAndMaintenance(t *testing.T) {
	s, ts, k, osProxy, token := newP2ATestEnv(t)
	s.mihomoExePath, _ = os.Executable()
	ctx := t.Context()
	osProxy.settings.AutoConfigURL = "https://private-value.invalid/pac"
	check := func(step string) doctorReport {
		t.Helper()
		resp, raw := doAuthJSON(t, ts, token, http.MethodGet, "/api/doctor", nil)
		var d doctorReport
		if resp.StatusCode != 200 || json.Unmarshal(raw, &d) != nil || d.NextStep != step || d.SystemProxy != "pac" || strings.Contains(string(raw), "private-value") {
			t.Fatalf("%s: %s", step, raw)
		}
		return d
	}
	if len(check("choose_source").Profiles) != 0 {
		t.Fatal("unexpected profiles")
	}
	rec := seedLocalProfile(t, s, s.store, "p", "private-value", websiteFixture)
	check("review_candidates")
	if err := s.store.SetActiveProfile(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	if check("start_kernel").MixedPort != 0 {
		t.Fatal("unverified port reported")
	}
	k.state = kernel.StateStarting
	check("wait_for_kernel")
	k.state = kernel.StateRunning
	d := check("verify_traffic")
	if d.MixedPort != k.mixedPort || !d.Connected || !d.Profiles[0].Active || !d.Profiles[0].HasContent || k.reloadedCount != 0 {
		t.Fatal(d)
	}
	k.state = kernel.StateDegraded
	check("inspect_kernel")
}

func TestDoctorProfileIssues(t *testing.T) {
	now := time.Now()
	p := store.ProfileSummary{ProfileRecord: store.ProfileRecord{Kind: "remote", ExpireAt: now, LastError: "private-value", UploadBytes: 3, DownloadBytes: 7, TotalBytes: 10}}
	v := summarizeProfile(p, now)
	if !slices.Equal(v.Issues, []string{"missing_content", "profile_error", "expired", "quota_exhausted"}) {
		t.Fatal(v)
	}
	p.ExpireAt = now.Add(time.Hour)
	p.LastError = ""
	p.HasContent = true
	p.TotalBytes = 0
	p.Active = true
	v = summarizeProfile(p, now)
	d := doctorReport{KernelMode: "managed", KernelState: "running", Connected: true, Profiles: []doctorProfile{v}}
	if !slices.Equal(v.Issues, []string{"expires_within_week"}) || d.next() != "review_profile" {
		t.Fatal(d)
	}
	d.KernelMode = "external"
	if d.next() != "inspect_external" {
		t.Fatal(d)
	}
}
