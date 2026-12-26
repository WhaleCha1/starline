package apiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientMutatingHeadersNoOrigin(t *testing.T) {
	var gotMethod, gotCT, gotOrigin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotCT = r.Header.Get("Content-Type")
		gotOrigin = r.Header.Get("Origin")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	c, err := New(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var out map[string]any
	_, _, err = c.DoJSON(context.Background(), http.MethodDelete, "/api/proxies/test/fixed", nil, nil, &out)
	if err != nil {
		t.Fatalf("DoJSON DELETE: %v", err)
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

func TestClientExitCodeMapping(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		path     string
		body     string
		wantCode int
	}{
		{"bad args", 400, "/api/rules/match", `{"error":"invalid target"}`, ExitBadArgs},
		{"confirm refused 400", 400, "/api/connections/close", `{"error":"confirm required"}`, ExitConfirmRefused},
		{"confirm required code", 400, "/api/tun", `{"code":"confirm_required","error":"explicit flag needed"}`, ExitConfirmRefused},
		{"unauthorized 401", 401, "/api/overview", `{"error":"unauthorized"}`, ExitAuthFail},
		{"csrf forbidden", 403, "/api/mode", `{"error":"forbidden"}`, ExitAuthFail},
		{"publish conflict", 409, "/api/config/publish", `{"error":"validation failed"}`, ExitValidationFail},
		{"publish check_failed code", 409, "/api/config/publish", `{"code":"check_failed","error_summary":"invariant failed"}`, ExitValidationFail},
		{"publish port_in_use code", 409, "/api/config/publish", `{"code":"port_in_use","error":"7897 busy"}`, ExitBusy},
		{"activate validation conflict", 409, "/api/profiles/p1/activate", `{"error":"schema invalid"}`, ExitValidationFail},
		{"activate port conflict", 409, "/api/profiles/p1/activate", `{"error":"port 7897 already in use"}`, ExitBusy},
		{"conflict busy", 409, "/api/proxies/test", `{"error":"busy"}`, ExitBusy},
		{"precondition failed 412", 412, "/api/profiles/p1/overrides", `{"code":"etag_mismatch","error":"modified concurrently"}`, ExitBusy},
		{"unprocessable entity", 422, "/api/profiles/p1/activate", `{"error":"invalid yaml"}`, ExitValidationFail},
		{"reload_error fallback", 422, "/api/rules/global", `{"ok":false,"reload_error":"bad reload"}`, ExitValidationFail},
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

			c, _ := New(srv.URL, 5*time.Second)
			_, _, err := c.DoJSON(context.Background(), http.MethodPost, tc.path, nil, map[string]any{}, nil)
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
			if tc.name == "reload_error fallback" && !strings.Contains(ce.Msg, "bad reload") {
				t.Errorf("expected reload_error msg, got %q", ce.Msg)
			}
			if tc.name == "publish check_failed code" && !strings.Contains(ce.Msg, "invariant failed") {
				t.Errorf("expected error_summary msg, got %q", ce.Msg)
			}
		})
	}
}

func TestClientTimeoutAndUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, _ := New(srv.URL, 40*time.Millisecond)
	_, _, err := c.DoJSON(context.Background(), http.MethodGet, "/api/health", nil, nil, nil)
	var ce *CLIError
	if !errors.As(err, &ce) || ce.Code != ExitTimeout {
		t.Fatalf("expected ExitTimeout, got %v", err)
	}

	c2, _ := New("http://127.0.0.1:1", 200*time.Millisecond)
	_, _, err2 := c2.DoJSON(context.Background(), http.MethodGet, "/api/health", nil, nil, nil)
	if !errors.As(err2, &ce) || ce.Code != ExitUnreachable {
		t.Fatalf("expected ExitUnreachable, got %v", err2)
	}
}

func TestClientStreamSSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte(": ping\n\n"))
		_, _ = w.Write([]byte("id: 1\ndata: {\"id\":1,\"message\":\"hello\"}\n\n"))
		_, _ = w.Write([]byte("event: dropped\ndata: {\"reason\":\"overflow\",\"dropped_count\":3}\n\n"))
		_, _ = w.Write([]byte("id: 2\nevent: log\ndata: {\"id\":2,\ndata: \"message\":\"world\"}\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	c, _ := New(srv.URL, 5*time.Second)
	var got []string
	err := c.StreamSSE(context.Background(), "/api/logs/stream", nil, func(b []byte) error {
		got = append(got, string(b))
		return nil
	})
	if err != nil {
		t.Fatalf("StreamSSE: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d events, want 2 (dropped must be skipped): %v", len(got), got)
	}
	if !strings.Contains(got[1], "\n") {
		t.Errorf("expected multi-line data joined by newline, got %q", got[1])
	}
}

func TestClientStreamSSEEventsFullFrames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(": keepalive\n\n"))
		_, _ = w.Write([]byte("id: 10\nevent: snapshot\ndata: {\"id\":10,\"type\":\"snapshot\"}\n\n"))
		_, _ = w.Write([]byte("event: dropped\ndata: {\"reason\":\"replay_gap\",\"since_id\":5}\n\n"))
		_, _ = w.Write([]byte("id: 11\nevent: mode.changed\ndata: line1\ndata: line2\n\n"))
	}))
	defer srv.Close()

	c, _ := New(srv.URL, 5*time.Second)
	var events []SSEEvent
	err := c.StreamSSEEvents(context.Background(), "/api/events", nil, func(ev SSEEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamSSEEvents: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("got %d frames, want 3: %+v", len(events), events)
	}
	if events[0].ID != "10" || events[0].Event != "snapshot" || string(events[0].Data) != `{"id":10,"type":"snapshot"}` {
		t.Errorf("frame 0 = %+v", events[0])
	}
	if events[1].ID != "" || events[1].Event != "dropped" || !strings.Contains(string(events[1].Data), `"replay_gap"`) {
		t.Errorf("frame 1 = %+v", events[1])
	}
	if events[2].ID != "11" || events[2].Event != "mode.changed" || string(events[2].Data) != "line1\nline2" {
		t.Errorf("frame 2 = %+v", events[2])
	}
}

func TestClientRateLimitRetryAfter(t *testing.T) {
	cases := []struct {
		name       string
		sse        bool
		retryAfter string
		wantSubstr string
	}{
		{"numeric seconds", false, "42", "retry after 42s"},
		{"zero seconds", false, "0", "retry immediately"},
		{"missing header", false, "", "rate limited / cooldown"},
		{"non-numeric header", false, "Wed, 21 Oct 2015 07:28:00 GMT", "rate limited / cooldown"},
		{"sse numeric seconds", true, "15", "retry after 15s"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"too many requests"}`))
			}))
			defer srv.Close()

			c, _ := New(srv.URL, 5*time.Second)
			var err error
			if tc.sse {
				err = c.StreamSSEEvents(context.Background(), "/api/events", nil, nil)
			} else {
				_, _, err = c.DoJSON(context.Background(), http.MethodPost, "/api/cache/flush", nil, map[string]any{}, nil)
			}
			var ce *CLIError
			if !errors.As(err, &ce) {
				t.Fatalf("expected *CLIError, got %v", err)
			}
			if ce.Code != ExitBusy {
				t.Errorf("exit code = %d, want %d", ce.Code, ExitBusy)
			}
			if !strings.Contains(ce.Msg, tc.wantSubstr) {
				t.Errorf("error msg = %q, want substring %q", ce.Msg, tc.wantSubstr)
			}
		})
	}
}

func TestClientURLValidation(t *testing.T) {
	if _, err := New("ftp://127.0.0.1:9099", time.Second); err == nil {
		t.Errorf("expected invalid scheme error")
	}
}

func TestClientBearerHeaderAndDownloadZIP(t *testing.T) {
	var gotJSONAuth, gotSSEAuth, gotZIPAuth, gotZIPOrigin, gotIfMatch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			gotJSONAuth = r.Header.Get("Authorization")
			gotIfMatch = r.Header.Get("If-Match")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("ETag", `W/"etag-1"`)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/api/logs/stream":
			gotSSEAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":1}\n\n"))
		case "/api/diag/export":
			gotZIPAuth = r.Header.Get("Authorization")
			gotZIPOrigin = r.Header.Get("Origin")
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="diag.zip"`)
			_, _ = w.Write([]byte("PK\x03\x04fake"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := NewWithToken(srv.URL, 5*time.Second, "test-token-value")
	if err != nil {
		t.Fatalf("NewWithToken: %v", err)
	}
	_, _, respHdr, err := c.DoJSONWithHeaders(context.Background(), http.MethodGet, "/api/health", nil, http.Header{"If-Match": []string{`W/"etag-0"`}}, nil, nil)
	if err != nil {
		t.Fatalf("DoJSONWithHeaders: %v", err)
	}
	if gotIfMatch != `W/"etag-0"` || respHdr.Get("ETag") != `W/"etag-1"` {
		t.Errorf("headers mismatch: gotIfMatch=%q respETag=%q", gotIfMatch, respHdr.Get("ETag"))
	}
	if err := c.StreamSSE(context.Background(), "/api/logs/stream", nil, func([]byte) error { return nil }); err != nil {
		t.Fatalf("StreamSSE: %v", err)
	}
	var zipBuf bytes.Buffer
	n, cd, err := c.DownloadZIP(context.Background(), http.MethodPost, "/api/diag/export", nil, &zipBuf)
	if err != nil {
		t.Fatalf("DownloadZIP: %v", err)
	}
	if n != int64(len("PK\x03\x04fake")) || !strings.Contains(cd, "diag.zip") {
		t.Errorf("DownloadZIP got n=%d cd=%q", n, cd)
	}
	want := "Bearer test-token-value"
	if gotJSONAuth != want || gotSSEAuth != want || gotZIPAuth != want {
		t.Errorf("auth headers = (%q, %q, %q), want %q", gotJSONAuth, gotSSEAuth, gotZIPAuth, want)
	}
	if gotZIPOrigin != "" {
		t.Errorf("DownloadZIP Origin = %q, want empty", gotZIPOrigin)
	}
}

func TestFormatAndReportHelpers(t *testing.T) {
	if got := JoinChain([]string{"A", "B"}, " › "); got != "A › B" {
		t.Errorf("JoinChain = %q", got)
	}
	if got := JoinChain(nil, " > "); got != "-" {
		t.Errorf("JoinChain nil = %q", got)
	}
	if got := TruncateID("1234567890"); got != "12345678" {
		t.Errorf("TruncateID = %q", got)
	}
	if AsString(nil, "k") != "" || AsBool(nil, "k") || AsInt(nil, "k") != 0 || AsSlice(nil, "k") != nil || AsMap(nil, "k") != nil {
		t.Errorf("nil map helpers should return zero values")
	}

	var buf bytes.Buffer
	code := ReportError(&buf, true, ValidateArgsErr("bad flag"))
	if code != ExitBadArgs || !strings.Contains(buf.String(), `"exit_code": 2`) {
		t.Errorf("ReportError JSON = code %d body %q", code, buf.String())
	}

	// Wrapped *CLIError must retain its exit code via errors.As.
	buf.Reset()
	wrapped := fmt.Errorf("outer context: %w", ExitErr(ExitBusy, "locked"))
	code = ReportError(&buf, true, wrapped)
	if code != ExitBusy || !strings.Contains(buf.String(), `"exit_code": 8`) {
		t.Errorf("ReportError wrapped = code %d body %q", code, buf.String())
	}

	// Compact JSON helpers emit single-line output.
	buf.Reset()
	if err := PrintJSONCompact(&buf, map[string]any{"a": 1, "b": "x"}); err != nil {
		t.Fatalf("PrintJSONCompact: %v", err)
	}
	if strings.Count(strings.TrimSpace(buf.String()), "\n") != 0 || !strings.Contains(buf.String(), `"a":1`) {
		t.Errorf("PrintJSONCompact = %q", buf.String())
	}
	buf.Reset()
	if err := PrintRawJSONCompact(&buf, []byte("{\n  \"k\": \"v\"\n}")); err != nil {
		t.Fatalf("PrintRawJSONCompact: %v", err)
	}
	if strings.TrimSpace(buf.String()) != `{"k":"v"}` {
		t.Errorf("PrintRawJSONCompact = %q", buf.String())
	}
	buf.Reset()
	code = ReportErrorCompact(&buf, true, true, ExitErr(ExitBadArgs, "oops"))
	if code != ExitBadArgs || strings.Count(strings.TrimSpace(buf.String()), "\n") != 0 || !strings.Contains(buf.String(), `"exit_code":2`) {
		t.Errorf("ReportErrorCompact = code %d body %q", code, buf.String())
	}
}
