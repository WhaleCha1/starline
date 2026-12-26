package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/netguard"
	"starline/internal/profile"
	"starline/internal/store"
)

func newRefreshTestServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "profiles.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := NewServerWithDeps(Deps{
		Store:   st,
		Fetcher: profile.NewFetcher(netguard.Options{AllowLoopbackForTest: true}, 1<<20),
	})
	s.protectFn = func(b []byte) ([]byte, error) { return b, nil }
	s.unprotectFn = s.protectFn
	return s
}

func TestManualRefreshRejectsEditedSource(t *testing.T) {
	s := newRefreshTestServer(t)
	ctx := context.Background()
	for _, edit := range []string{`{"url":"https://new.example/sub"}`, `{"user_agent":"new-client"}`} {
		for _, status := range []int{200, 304, 400} {
			t.Run(fmt.Sprintf("%s/%d", edit, status), func(t *testing.T) {
				// The provider replies only after the new subscription settings are saved.
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					update := httptest.NewRequest("PUT", "/api/profiles/p", strings.NewReader(edit))
					update.SetPathValue("id", "p")
					update.Header.Set("Content-Type", "application/json")
					out := httptest.NewRecorder()
					s.handleUpdateProfile(out, update)
					if out.Code != http.StatusOK {
						t.Errorf("update failed: %d %s", out.Code, out.Body.String())
					}
					w.Header().Set("ETag", `"stale"`)
					w.Header().Set("Subscription-Userinfo", "total=500")
					w.WriteHeader(status)
					if status == 200 {
						_, _ = w.Write([]byte("mixed-port: 7890\n"))
					}
				}))
				defer provider.Close()
				rec := store.ProfileRecord{ID: "p", Name: "test", Kind: store.ProfileKindRemote, URLEnc: []byte(provider.URL), ETag: `"previous"`, ContentYAMLEnc: []byte("original")}
				if err := s.store.UpsertProfile(ctx, rec); err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest("POST", "/api/profiles/p/refresh", nil)
				req.SetPathValue("id", "p")
				out := httptest.NewRecorder()
				s.handleRefreshProfile(out, req)
				if out.Code != http.StatusConflict || !strings.Contains(out.Body.String(), "refresh_source_changed") {
					t.Fatalf("refresh returned %d %s", out.Code, out.Body.String())
				}
				got, err := s.store.GetProfile(ctx, "p")
				if err != nil || got.SameSubscriptionSource(rec) || got.ETag != "" || got.LastError != "" || got.TotalBytes != 0 || !got.LastUpdatedAt.IsZero() || string(got.ContentYAMLEnc) != "original" {
					t.Fatalf("stale refresh changed edited profile: %+v err=%v", got, err)
				}
			})
		}
	}
}

func TestScheduledRefreshInvalidatesCachedShape(t *testing.T) {
	s := newRefreshTestServer(t)
	ctx := context.Background()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: [{name: A, type: ss}, {name: B, type: ss}]\n"))
	}))
	defer provider.Close()
	rec := store.ProfileRecord{ID: "p", Name: "test", Kind: store.ProfileKindRemote, URLEnc: []byte(provider.URL), UpdateIntervalMin: 1, ContentYAMLEnc: []byte("proxies: [{name: A, type: ss}]\n")}
	if err := s.store.UpsertProfile(ctx, rec); err != nil {
		t.Fatal(err)
	}
	checkCount := func(want int) {
		t.Helper()
		rows, err := s.store.ListProfileSummaries(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("summaries: %v %v", rows, err)
		}
		got := s.toProfileSummaryDTO(ctx, rows[0])
		if got.Shape == nil || got.Shape.ProxyCount != want {
			t.Fatalf("expected %d proxies, got %+v", want, got.Shape)
		}
	}
	checkCount(1)
	sched := profile.NewScheduler(profile.SchedulerOptions{
		Store: s.store, Fetcher: s.fetcher, DecryptFn: s.unprotectFn, EncryptFn: s.protectFn, ApplyLocker: s.apply,
	})
	if err := sched.TriggerNow(ctx); err != nil {
		t.Fatal(err)
	}
	checkCount(2)
}
