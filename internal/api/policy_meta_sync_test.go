package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestPolicyMetaSyncFromActiveConfig(t *testing.T) {
	s, ts, k, _, token := newP2ATestEnv(t)
	if err := os.MkdirAll(filepath.Dir(k.ActiveConfigPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(k.ActiveConfigPath(), []byte("profile:\n  store-selected: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Simulate profile activation / reload refreshing active policy metadata.
	s.refreshCollectorsFromKernel(t.Context())
	res, body := doAuthJSON(t, ts, token, http.MethodGet, "/api/config/runtime", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", res.StatusCode, body)
	}
	var got RuntimeConfigResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !got.StoreSelected {
		t.Fatalf("expected store_selected=true from active.yaml, got false")
	}

	// Update active.yaml back to false and confirm live metadata updates.
	if err := os.WriteFile(k.ActiveConfigPath(), []byte("profile:\n  store-selected: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.refreshCollectorsFromKernel(t.Context())
	res, body = doAuthJSON(t, ts, token, http.MethodGet, "/api/config/runtime", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", res.StatusCode, body)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.StoreSelected {
		t.Fatalf("expected store_selected=false after reload, got true")
	}
}
