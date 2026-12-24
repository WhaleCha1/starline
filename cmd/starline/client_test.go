package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAPIClientMutatingHeadersNoOrigin(t *testing.T) {
	var gotMethod, gotCT, gotOrigin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotCT = r.Header.Get("Content-Type")
		gotOrigin = r.Header.Get("Origin")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatalf("newAPIClient: %v", err)
	}

	var out map[string]any
	_, _, err = c.doJSON(context.Background(), http.MethodDelete, "/api/proxies/test/fixed", nil, nil, &out)
	if err != nil {
		t.Fatalf("doJSON DELETE: %v", err)
	}
	if gotMethod != http.MethodDelete {
		t.Errorf("method = %q, want DELETE", gotMethod)
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", gotCT)
	}
	if gotOrigin != "" {
		t.Errorf("Origin must be empty for CLI requests, got %q", gotOrigin)
	}
}

func TestAPIClientExitCodeMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		path     string
		body     string
		wantCode int
	}{
		{"bad args", 400, "/api/rules/match", `{"error":"invalid target"}`, ExitBadArgs},
		{"confirm refused 400", 400, "/api/connections/close", `{"error":"confirm required"}`, ExitConfirmRefused},
		{"unauthorized 401", 401, "/api/overview", `{"error":"unauthorized"}`, ExitAuthFail},
		{"csrf forbidden", 403, "/api/mode", `{"error":"forbidden"}`, ExitAuthFail},
		{"publish conflict", 409, "/api/config/publish", `{"error":"validation failed"}`, ExitValidationFail},
		{"conflict busy", 409, "/api/proxies/test", `{"error":"busy"}`, ExitBusy},
		{"locked busy", 423, "/api/mode", `{"error":"locked"}`, ExitBusy},
		{"service unavailable", 503, "/api/proxies", `{"error":"mihomo down"}`, ExitUnreachable},
		{"gateway timeout", 504, "/api/proxies/delay", `{"error":"timeout"}`, ExitTimeout},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c, _ := newAPIClient(srv.URL, 5*time.Second)
			_, _, err := c.doJSON(context.Background(), http.MethodPost, tc.path, nil, map[string]any{}, nil)
			if err == nil {
				t.Fatalf("expected error")
			}
			var ce *CLIError
			if !errors.As(err, &ce) {
				t.Fatalf("expected *CLIError, got %T: %v", err, err)
			}
			if ce.Code != tc.wantCode {
				t.Errorf("exit code = %d, want %d (msg=%s)", ce.Code, tc.wantCode, ce.Msg)
			}
		})
	}
}

func TestAPIClientTimeoutAndUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, _ := newAPIClient(srv.URL, 40*time.Millisecond)
	_, _, err := c.doJSON(context.Background(), http.MethodGet, "/api/health", nil, nil, nil)
	var ce *CLIError
	if !errors.As(err, &ce) || ce.Code != ExitTimeout {
		t.Fatalf("expected ExitTimeout, got %v", err)
	}

	// Closed port -> unreachable.
	c2, _ := newAPIClient("http://127.0.0.1:1", 200*time.Millisecond)
	_, _, err2 := c2.doJSON(context.Background(), http.MethodGet, "/api/health", nil, nil, nil)
	if !errors.As(err2, &ce) || ce.Code != ExitUnreachable {
		t.Fatalf("expected ExitUnreachable, got %v", err2)
	}
}

func TestAPIClientStreamSSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte(": ping\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":1,\"message\":\"hello\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":2,\"message\":\"world\"}\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	c, _ := newAPIClient(srv.URL, 5*time.Second)
	var got []string
	err := c.streamSSE(context.Background(), "/api/logs/stream", nil, func(b []byte) error {
		got = append(got, string(b))
		return nil
	})
	if err != nil {
		t.Fatalf("streamSSE: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d events, want 2: %v", len(got), got)
	}
}

func TestSplitHostPortArg(t *testing.T) {
	// Sanity test for client URL validation.
	if _, err := newAPIClient("ftp://127.0.0.1:9099", time.Second); err == nil {
		t.Errorf("expected invalid scheme error")
	}
}

func TestAPIClientBearerHeader(t *testing.T) {
	var gotJSONAuth, gotSSEAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			gotJSONAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/logs/stream":
			gotSSEAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":1}\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := newAPIClientWithToken(srv.URL, 5*time.Second, "test-token-value")
	if err != nil {
		t.Fatalf("newAPIClientWithToken: %v", err)
	}
	if _, _, err := c.doJSON(context.Background(), http.MethodGet, "/api/health", nil, nil, nil); err != nil {
		t.Fatalf("doJSON: %v", err)
	}
	if err := c.streamSSE(context.Background(), "/api/logs/stream", nil, func([]byte) error { return nil }); err != nil {
		t.Fatalf("streamSSE: %v", err)
	}
	want := "Bearer test-token-value"
	if gotJSONAuth != want {
		t.Errorf("doJSON Authorization = %q, want %q", gotJSONAuth, want)
	}
	if gotSSEAuth != want {
		t.Errorf("streamSSE Authorization = %q, want %q", gotSSEAuth, want)
	}
}
