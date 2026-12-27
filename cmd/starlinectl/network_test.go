package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"starline/internal/apiclient"
)

func TestNetworkRecoverCommand(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Confirm bool `json:"confirm"`
		}
		if r.URL.Path != "/api/network/recover" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || !body.Confirm {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `{"ok":false,"tun":"failed","system_proxy":"restored"}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"tun":"disabled","system_proxy":"unchanged"}`)
	}))
	defer ts.Close()
	t.Setenv("STARLINE_AUTH_TOKEN", "test")
	run := func(want int, flags ...string) string {
		t.Helper()
		args := []string{"--addr", ts.URL, "--json", "--compact", "network", "recover"}
		out, stderr, code := execCtl(t, append(args, flags...)...)
		if code != want {
			t.Fatalf("got %d want %d: %s %s", code, want, out, stderr)
		}
		return out
	}
	run(apiclient.ExitConfirmRefused)
	run(0, "--dry-run")
	if calls.Load() != 0 {
		t.Fatal("request without confirmation")
	}
	if !strings.Contains(run(apiclient.ExitRuntimeErr, "--yes"), "restored") {
		t.Fatal("lost partial result")
	}
	if !strings.Contains(run(0, "--yes"), "disabled") {
		t.Fatal("lost success result")
	}
}
