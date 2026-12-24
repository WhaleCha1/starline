package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"starline/internal/mihomo"
)

func TestExternalMihomoAdapter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			_ = json.NewEncoder(w).Encode(mihomo.VersionResponse{Meta: true, Version: "v1.19.35"})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	adapter := NewExternalMihomoAdapter(mihomo.NewClient(srv.URL, ""), srv.URL).
		WithProxyURL("http://127.0.0.1:7897")
	var _ Manager = adapter

	if adapter.Mode() != "external" {
		t.Fatalf("Mode() = %q, want external", adapter.Mode())
	}
	if adapter.ProxyURL() != "http://127.0.0.1:7897" {
		t.Fatalf("ProxyURL() = %q", adapter.ProxyURL())
	}

	caps := adapter.Capabilities()
	if caps.ManageLifecycle || caps.ManageTUN || caps.ReloadConfig {
		t.Fatalf("expected all capabilities false, got %+v", caps)
	}

	st, err := adapter.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Connected || st.Mode != "external" || st.Version != "v1.19.35" || !st.Meta {
		t.Fatalf("unexpected status: %+v", st)
	}

	ctx := context.Background()
	for name, err := range map[string]error{
		"Start":        adapter.Start(ctx),
		"Stop":         adapter.Stop(ctx),
		"Reload":       adapter.Reload(ctx, "x.yaml"),
		"ReloadConfig": adapter.ReloadConfig(ctx, "x.yaml"),
		"SetTUN":       adapter.SetTUN(ctx, true),
	} {
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s expected ErrUnsupported, got %v", name, err)
		}
	}
}
