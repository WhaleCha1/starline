package profile

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/store"
)

func TestParseRetryAfterOverflowCapped(t *testing.T) {
	resp := &http.Response{Header: http.Header{}}
	resp.Header.Set("Retry-After", "9223372037")
	d, ok := parseRetryAfter(resp, 30*time.Second)
	if !ok || d != 30*time.Second {
		t.Fatalf("parseRetryAfter overflow = (%v, %v), want (30s, true)", d, ok)
	}
}

func TestSanitizeFetchErrRedactsRedirectURL(t *testing.T) {
	uErr := &url.Error{
		Op:  "Get",
		URL: "https://redirect.example/secret-path-token?token=supersecret123",
		Err: errors.New("dial failed"),
	}
	got := sanitizeFetchErr("https://initial.example/start", uErr)
	if strings.Contains(got, "secret-path-token") || strings.Contains(got, "supersecret123") {
		t.Fatalf("redirect secret leaked: %q", got)
	}
}

func TestImportClashRejectsTraversalAndYAMLBomb(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	outsideScript := filepath.Join(outside, "evil.js")
	if err := os.WriteFile(outsideScript, []byte("function main(c) { return c; }"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolveScriptFile(root, outsideScript); ok {
		t.Fatal("expected absolute path to be rejected by resolveScriptFile")
	}
	if _, ok := resolveScriptFile(root, "../"+filepath.Base(outside)+"/evil.js"); ok {
		t.Fatal("expected parent traversal to be rejected by resolveScriptFile")
	}

	// Escaping symlink inside import dir must be skipped.
	outsideYAML := filepath.Join(outside, "secret.yaml")
	if err := os.WriteFile(outsideYAML, []byte("proxies:\n  - {name: P, type: ss}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideYAML, filepath.Join(root, "link.yaml")); err == nil {
		bundle, err := ImportClashDir(root)
		if err != nil {
			t.Fatalf("ImportClashDir failed: %v", err)
		}
		if len(bundle.Profiles) != 0 {
			t.Fatalf("expected escaping symlink profile to be skipped, got %d", len(bundle.Profiles))
		}
	}

	// Billion-laughs YAML bomb must be rejected cleanly.
	bomb := "a0: &a0 [x, x]\n"
	for i := 1; i <= 25; i++ {
		bomb += "a" + string(rune('0'+i%10)) + string(rune('a'+i)) + ": &a" + string(rune('a'+i)) + " ["
		if i == 1 {
			bomb += "*a0, *a0]\n"
		} else {
			prev := "*a" + string(rune('a'+i-1))
			bomb += prev + ", " + prev + "]\n"
		}
	}
	bombPath := filepath.Join(root, "bomb.yaml")
	if err := os.WriteFile(bombPath, []byte(bomb), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportClashDir(bombPath); err == nil {
		t.Fatal("expected error for YAML bomb import")
	}
}

type getterFakeStore struct {
	mu      sync.Mutex
	records map[string]store.ProfileRecord
	upserts int
}

func (s *getterFakeStore) ListProfiles(context.Context) ([]store.ProfileRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.ProfileRecord, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, r)
	}
	return out, nil
}

func (s *getterFakeStore) GetProfile(_ context.Context, id string) (store.ProfileRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[id]
	if !ok {
		return store.ProfileRecord{}, sql.ErrNoRows
	}
	return r, nil
}

func (s *getterFakeStore) UpsertProfile(ctx context.Context, p store.ProfileRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[p.ID] = p
	s.upserts++
	return nil
}

type hookFetcher struct {
	fn func(ctx context.Context, rawURL, etag, ua string) (FetchResult, error)
}

func (f hookFetcher) Fetch(ctx context.Context, rawURL, etag, ua string) (FetchResult, error) {
	return f.fn(ctx, rawURL, etag, ua)
}

func TestSchedulerRefreshOneNoResurrectionOrStaleClobber(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	// Case 1: Profile deleted mid-fetch must not be resurrected.
	stDel := &getterFakeStore{records: map[string]store.ProfileRecord{
		"p1": {ID: "p1", Name: "Old", Kind: store.ProfileKindRemote, URLEnc: []byte("https://a.example"), UpdateIntervalMin: 60},
	}}
	schedDel := NewScheduler(SchedulerOptions{
		Store: stDel,
		Fetcher: hookFetcher{fn: func(context.Context, string, string, string) (FetchResult, error) {
			stDel.mu.Lock()
			delete(stDel.records, "p1")
			stDel.mu.Unlock()
			return FetchResult{Body: []byte("mixed-port: 7890\n"), ETag: `"v2"`, FetchedAt: now}, nil
		}},
		DecryptFn: func(b []byte) ([]byte, error) { return b, nil },
		EncryptFn: func(b []byte) ([]byte, error) { return b, nil },
		NowFn:     func() time.Time { return now },
	})
	if err := schedDel.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow delete case failed: %v", err)
	}
	if _, ok := stDel.records["p1"]; ok {
		t.Fatal("deleted profile was resurrected by stale snapshot upsert")
	}

	// Case 2: Concurrent rename and active=false mid-fetch must be preserved (and ValidateAndApplyActive skipped).
	stEdit := &getterFakeStore{records: map[string]store.ProfileRecord{
		"p1": {ID: "p1", Name: "OldName", Kind: store.ProfileKindRemote, URLEnc: []byte("https://a.example"), UpdateIntervalMin: 60, Active: true},
	}}
	appliedCalled := false
	schedEdit := NewScheduler(SchedulerOptions{
		Store: stEdit,
		Fetcher: hookFetcher{fn: func(context.Context, string, string, string) (FetchResult, error) {
			stEdit.mu.Lock()
			r := stEdit.records["p1"]
			r.Name = "Renamed"
			r.Active = false
			stEdit.records["p1"] = r
			stEdit.mu.Unlock()
			return FetchResult{Body: []byte("mixed-port: 7890\n"), ETag: `"v2"`, FetchedAt: now}, nil
		}},
		ValidateAndApplyActive: func(context.Context, string, []byte) error {
			appliedCalled = true
			return nil
		},
		DecryptFn: func(b []byte) ([]byte, error) { return b, nil },
		EncryptFn: func(b []byte) ([]byte, error) { return b, nil },
		NowFn:     func() time.Time { return now },
	})
	if err := schedEdit.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow edit case failed: %v", err)
	}
	if appliedCalled {
		t.Fatal("ValidateAndApplyActive must not run when profile became inactive during fetch")
	}
	got := stEdit.records["p1"]
	if got.Name != "Renamed" || got.Active {
		t.Fatalf("stale snapshot clobbered metadata: %+v", got)
	}

	// Case 3: Canceled ctx right after ValidateAndApplyActive succeeds still persists via WithoutCancel.
	ctx, cancel := context.WithCancel(context.Background())
	stCancel := &getterFakeStore{records: map[string]store.ProfileRecord{
		"p1": {ID: "p1", Name: "Act", Kind: store.ProfileKindRemote, URLEnc: []byte("https://a.example"), UpdateIntervalMin: 60, Active: true},
	}}
	schedCancel := NewScheduler(SchedulerOptions{
		Store: stCancel,
		Fetcher: hookFetcher{fn: func(context.Context, string, string, string) (FetchResult, error) {
			return FetchResult{Body: []byte("mixed-port: 7890\n"), ETag: `"v3"`, FetchedAt: now}, nil
		}},
		ValidateAndApplyActive: func(context.Context, string, []byte) error {
			cancel()
			return nil
		},
		DecryptFn: func(b []byte) ([]byte, error) { return b, nil },
		EncryptFn: func(b []byte) ([]byte, error) { return b, nil },
		NowFn:     func() time.Time { return now },
	})
	if err := schedCancel.TriggerNow(ctx); err != nil {
		t.Fatalf("expected detached post-reload commit to succeed, got %v", err)
	}
	if stCancel.records["p1"].ETag != `"v3"` {
		t.Fatalf("expected ETag v3 committed after reload despite canceled ctx, got %q", stCancel.records["p1"].ETag)
	}
}

func TestSchedulerValidateAndApplyActiveWithCommit(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	st := &getterFakeStore{records: map[string]store.ProfileRecord{
		"p1": {ID: "p1", Name: "Act", Kind: store.ProfileKindRemote, URLEnc: []byte("https://a.example"), ETag: `"v1"`, UpdateIntervalMin: 60, Active: true},
	}}
	commitCalled := false
	sched := NewScheduler(SchedulerOptions{
		Store: st,
		Fetcher: hookFetcher{fn: func(context.Context, string, string, string) (FetchResult, error) {
			return FetchResult{Body: []byte("mixed-port: 7890\n"), ETag: `"v2"`, FetchedAt: now}, nil
		}},
		ValidateAndApplyActiveWithCommit: func(ctx context.Context, id string, body []byte, commit func(context.Context) error) error {
			commitCalled = true
			return commit(ctx)
		},
		DecryptFn: func(b []byte) ([]byte, error) { return b, nil },
		EncryptFn: func(b []byte) ([]byte, error) { return b, nil },
		NowFn:     func() time.Time { return now },
	})
	if err := sched.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow failed: %v", err)
	}
	if !commitCalled || st.records["p1"].ETag != `"v2"` {
		t.Fatalf("expected commit hook to persist v2, commitCalled=%v rec=%+v", commitCalled, st.records["p1"])
	}
}
