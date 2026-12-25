package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"starline/internal/mihomo"
)

type mockTeardownController struct {
	mu             sync.Mutex
	server         *httptest.Server
	proxies        map[string]mihomo.ProxyInfo
	getConnsHook   func(call int) (int, []mihomo.Connection)
	deleteHook     func(id string, attempt int) int
	connsCallCount int
	switchCount    int
	deletedIDs     []string
	deleteAttempts map[string]int
}

func newMockTeardownController(t *testing.T, group, initial, target string) *mockTeardownController {
	t.Helper()
	m := &mockTeardownController{
		proxies: map[string]mihomo.ProxyInfo{
			group: {
				Name: group,
				Type: "Selector",
				Now:  initial,
				All:  []string{initial, target},
			},
			initial: {Name: initial, Type: "Trojan", Alive: true},
			target:  {Name: target, Type: "Trojan", Alive: true},
		},
		deleteAttempts: make(map[string]int),
	}

	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			m.mu.Lock()
			snap := make(map[string]mihomo.ProxyInfo, len(m.proxies))
			for k, v := range m.proxies {
				snap[k] = v
			}
			m.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(mihomo.ProxiesResponse{Proxies: snap})

		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			g, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/proxies/"))
			if err != nil {
				http.Error(w, "bad path", http.StatusBadRequest)
				return
			}
			var body struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			m.mu.Lock()
			info := m.proxies[g]
			info.Now = body.Name
			m.proxies[g] = info
			m.switchCount++
			m.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			m.mu.Lock()
			m.connsCallCount++
			call := m.connsCallCount
			hook := m.getConnsHook
			m.mu.Unlock()
			status := http.StatusOK
			var conns []mihomo.Connection
			if hook != nil {
				status, conns = hook(call)
			}
			if status != http.StatusOK {
				http.Error(w, "connections error", status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(mihomo.ConnectionsSnapshot{Connections: conns})

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			id, err := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/connections/"))
			if err != nil {
				http.Error(w, "bad id", http.StatusBadRequest)
				return
			}
			m.mu.Lock()
			m.deleteAttempts[id]++
			attempt := m.deleteAttempts[id]
			hook := m.deleteHook
			m.deletedIDs = append(m.deletedIDs, id)
			m.mu.Unlock()
			status := http.StatusNoContent
			if hook != nil {
				status = hook(id, attempt)
			}
			w.WriteHeader(status)

		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockTeardownController) deletedSnapshot() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.deletedIDs))
	copy(out, m.deletedIDs)
	sort.Strings(out)
	return out
}

func (m *mockTeardownController) connsCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connsCallCount
}

func makeTestConn(id, start, host, dstIP, dstPort string, chains ...string) mihomo.Connection {
	return mihomo.Connection{
		ID:     id,
		Start:  start,
		Chains: chains,
		Metadata: mihomo.Metadata{
			Host:            host,
			DestinationIP:   dstIP,
			DestinationPort: dstPort,
		},
	}
}

func invokeSwitchProxy(t *testing.T, srv *Server, group, target string, closeConns bool) (*httptest.ResponseRecorder, SwitchProxyResponse) {
	t.Helper()
	payload, err := json.Marshal(SwitchProxyRequest{
		Target:     target,
		CloseConns: closeConns,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/proxies/"+url.PathEscape(group), bytes.NewReader(payload))
	req.SetPathValue("group", group)
	rec := httptest.NewRecorder()
	srv.handleSwitchProxy(rec, req)

	var resp SwitchProxyResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v (body=%s)", err, rec.Body.String())
		}
	}
	return rec, resp
}

func TestSwitchProxyTeardownClosesOnlyFrozenMatches(t *testing.T) {
	const (
		group  = "AI-Group"
		prev   = "Shared-Relay"
		target = "Exit-B"
	)
	mock := newMockTeardownController(t, group, prev, target)

	before := []mihomo.Connection{
		makeTestConn("c-match-1", "2026-12-25T01:00:00Z", "api.openai.com", "1.1.1.1", "443", prev, group),
		makeTestConn("c-match-2", "2026-12-25T01:00:01Z", "gemini.google.com", "2.2.2.2", "443", prev, group),
		// Shares `prev` relay node, but belongs to a different group — MUST NOT be closed.
		makeTestConn("c-other-group", "2026-12-25T01:00:02Z", "video.example.com", "3.3.3.3", "443", prev, "Media-Group"),
		// Will be replaced with colliding ID + different Start after switch.
		makeTestConn("c-collide-start", "2026-12-25T01:00:03Z", "docs.example.com", "4.4.4.4", "443", prev, group),
		// Will be replaced with colliding ID + different Host after switch.
		makeTestConn("c-collide-host", "2026-12-25T01:00:04Z", "old.example.com", "5.5.5.5", "443", prev, group),
		// Will vanish naturally before post-switch verify.
		makeTestConn("c-gone", "2026-12-25T01:00:05Z", "gone.example.com", "6.6.6.6", "443", prev, group),
	}

	after := []mihomo.Connection{
		makeTestConn("c-match-1", "2026-12-25T01:00:00Z", "api.openai.com", "1.1.1.1", "443", prev, group),
		makeTestConn("c-match-2", "2026-12-25T01:00:01Z", "gemini.google.com", "2.2.2.2", "443", prev, group),
		makeTestConn("c-other-group", "2026-12-25T01:00:02Z", "video.example.com", "3.3.3.3", "443", prev, "Media-Group"),
		// Newly opened connection with exact same Host/DstIP/DstPort (and even Start) but new ID.
		makeTestConn("c-new-same-host", "2026-12-25T01:00:00Z", "api.openai.com", "1.1.1.1", "443", target, group),
		// Newly opened connection with exact same Host/DstIP/DstPort and newer Start.
		makeTestConn("c-new-newer-start", "2026-12-25T01:00:10Z", "api.openai.com", "1.1.1.1", "443", target, group),
		// ID collision: different Start.
		makeTestConn("c-collide-start", "2026-12-25T01:00:99Z", "docs.example.com", "4.4.4.4", "443", target, group),
		// ID collision: different Host.
		makeTestConn("c-collide-host", "2026-12-25T01:00:04Z", "new.example.com", "5.5.5.5", "443", target, group),
	}

	mock.getConnsHook = func(call int) (int, []mihomo.Connection) {
		if call == 1 {
			return http.StatusOK, before
		}
		return http.StatusOK, after
	}

	srv := &Server{mihomo: mihomo.NewClient(mock.server.URL, "")}
	rec, resp := invokeSwitchProxy(t, srv, group, target, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d body=%s", rec.Code, rec.Body.String())
	}
	if resp.Now != target || resp.Previous != prev {
		t.Fatalf("unexpected switch result: %+v", resp)
	}
	if resp.ClosedConns != 2 {
		t.Fatalf("expected closed_conns=2, got %d", resp.ClosedConns)
	}
	wantDeleted := []string{"c-match-1", "c-match-2"}
	if got := mock.deletedSnapshot(); !slices.Equal(got, wantDeleted) {
		t.Fatalf("deleted IDs = %v, want %v", got, wantDeleted)
	}
}

func TestSwitchProxyTeardownRespectsCloseConnsFalse(t *testing.T) {
	mock := newMockTeardownController(t, "Main", "Node-A", "Node-B")
	mock.getConnsHook = func(call int) (int, []mihomo.Connection) {
		return http.StatusOK, []mihomo.Connection{
			makeTestConn("c1", "2026-12-25T01:00:00Z", "example.com", "1.1.1.1", "443", "Node-A", "Main"),
		}
	}

	srv := &Server{mihomo: mihomo.NewClient(mock.server.URL, "")}
	rec, resp := invokeSwitchProxy(t, srv, "Main", "Node-B", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d body=%s", rec.Code, rec.Body.String())
	}
	if resp.ClosedConns != 0 {
		t.Fatalf("expected closed_conns=0, got %d", resp.ClosedConns)
	}
	if got := mock.deletedSnapshot(); len(got) != 0 {
		t.Fatalf("expected 0 DELETE calls, got %v", got)
	}
	if calls := mock.connsCalls(); calls != 0 {
		t.Fatalf("expected 0 GET /connections calls when close_conns=false, got %d", calls)
	}
}

func TestSwitchProxyTeardownDegradesGracefullyOnConnections500(t *testing.T) {
	t.Run("freeze_500", func(t *testing.T) {
		mock := newMockTeardownController(t, "Main", "Node-A", "Node-B")
		mock.getConnsHook = func(call int) (int, []mihomo.Connection) {
			return http.StatusInternalServerError, nil
		}

		srv := &Server{mihomo: mihomo.NewClient(mock.server.URL, "")}
		rec, resp := invokeSwitchProxy(t, srv, "Main", "Node-B", true)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK even when freeze returns 500, got %d body=%s", rec.Code, rec.Body.String())
		}
		if resp.Now != "Node-B" || resp.ClosedConns != 0 {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if got := mock.deletedSnapshot(); len(got) != 0 {
			t.Fatalf("expected 0 DELETE calls, got %v", got)
		}
	})

	t.Run("verify_500", func(t *testing.T) {
		mock := newMockTeardownController(t, "Main", "Node-A", "Node-B")
		mock.getConnsHook = func(call int) (int, []mihomo.Connection) {
			if call == 1 {
				return http.StatusOK, []mihomo.Connection{
					makeTestConn("c1", "2026-12-25T01:00:00Z", "example.com", "1.1.1.1", "443", "Node-A", "Main"),
				}
			}
			return http.StatusInternalServerError, nil
		}

		srv := &Server{mihomo: mihomo.NewClient(mock.server.URL, "")}
		rec, resp := invokeSwitchProxy(t, srv, "Main", "Node-B", true)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK even when verify returns 500, got %d body=%s", rec.Code, rec.Body.String())
		}
		if resp.Now != "Node-B" || resp.ClosedConns != 0 {
			t.Fatalf("unexpected response: %+v", resp)
		}
		if got := mock.deletedSnapshot(); len(got) != 0 {
			t.Fatalf("expected 0 DELETE calls, got %v", got)
		}
	})
}

func TestSwitchProxyTeardownCapsFrozenSnapshotAt256(t *testing.T) {
	mock := newMockTeardownController(t, "Main", "Node-A", "Node-B")
	conns := make([]mihomo.Connection, 300)
	for i := range conns {
		conns[i] = makeTestConn(
			fmt.Sprintf("c-%03d", i),
			"2026-12-25T01:00:00Z",
			"cap.example.com",
			"1.1.1.1",
			"443",
			"Node-A",
			"Main",
		)
	}
	mock.getConnsHook = func(call int) (int, []mihomo.Connection) {
		return http.StatusOK, conns
	}

	srv := &Server{mihomo: mihomo.NewClient(mock.server.URL, "")}
	frozen := srv.freezeAffectedConnections(context.Background(), srv.mihomo, "Main", "Node-A")
	if len(frozen) != maxFrozenConns {
		t.Fatalf("expected frozen cap %d, got %d", maxFrozenConns, len(frozen))
	}
}

func TestSwitchProxyTeardownFollowUpRetriesStraggler(t *testing.T) {
	mock := newMockTeardownController(t, "Main", "Node-A", "Node-B")
	conn := makeTestConn("c-flaky", "2026-12-25T01:00:00Z", "flaky.example.com", "9.9.9.9", "443", "Node-A", "Main")
	mock.getConnsHook = func(call int) (int, []mihomo.Connection) {
		return http.StatusOK, []mihomo.Connection{conn}
	}
	mock.deleteHook = func(id string, attempt int) int {
		if id == "c-flaky" && attempt == 1 {
			return http.StatusInternalServerError
		}
		return http.StatusNoContent
	}

	srv := &Server{mihomo: mihomo.NewClient(mock.server.URL, "")}
	rec, resp := invokeSwitchProxy(t, srv, "Main", "Node-B", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d body=%s", rec.Code, rec.Body.String())
	}
	if resp.ClosedConns != 1 {
		t.Fatalf("expected closed_conns=1 after follow-up retry, got %d", resp.ClosedConns)
	}
	if got := mock.deletedSnapshot(); len(got) != 2 || got[0] != "c-flaky" || got[1] != "c-flaky" {
		t.Fatalf("expected 2 close attempts on c-flaky, got %v", got)
	}
}

func TestMatchesFrozenEvidence(t *testing.T) {
	base := frozenConnEvidence{
		ID:      "id-1",
		Start:   "2026-12-25T01:00:00Z",
		Host:    "api.example.com",
		DstIP:   "10.0.0.1",
		DstPort: "443",
	}
	if !matchesFrozenEvidence(base, makeTestConn("id-1", "2026-12-25T01:00:00Z", "api.example.com", "10.0.0.1", "443")) {
		t.Fatal("expected exact match to return true")
	}
	if matchesFrozenEvidence(base, makeTestConn("id-2", "2026-12-25T01:00:00Z", "api.example.com", "10.0.0.1", "443")) {
		t.Fatal("expected mismatched ID to return false")
	}
	if matchesFrozenEvidence(base, makeTestConn("id-1", "2026-12-25T01:00:01Z", "api.example.com", "10.0.0.1", "443")) {
		t.Fatal("expected mismatched Start to return false")
	}
	if matchesFrozenEvidence(base, makeTestConn("id-1", "2026-12-25T01:00:00Z", "other.example.com", "10.0.0.1", "443")) {
		t.Fatal("expected mismatched Host to return false")
	}
	if matchesFrozenEvidence(base, makeTestConn("id-1", "2026-12-25T01:00:00Z", "api.example.com", "10.0.0.2", "443")) {
		t.Fatal("expected mismatched DstIP to return false")
	}
	if matchesFrozenEvidence(base, makeTestConn("id-1", "2026-12-25T01:00:00Z", "api.example.com", "10.0.0.1", "8443")) {
		t.Fatal("expected mismatched DstPort to return false")
	}
}
