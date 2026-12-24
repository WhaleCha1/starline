package profile

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/store"
)

type fakeProfileStore struct {
	mu       sync.Mutex
	profiles map[string]store.ProfileRecord
}

func newFakeProfileStore(recs ...store.ProfileRecord) *fakeProfileStore {
	m := make(map[string]store.ProfileRecord, len(recs))
	for _, r := range recs {
		m[r.ID] = r
	}
	return &fakeProfileStore{profiles: m}
}

func (s *fakeProfileStore) ListProfiles(context.Context) ([]store.ProfileRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.ProfileRecord, 0, len(s.profiles))
	for _, r := range s.profiles {
		out = append(out, r)
	}
	return out, nil
}

func (s *fakeProfileStore) UpsertProfile(_ context.Context, p store.ProfileRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.profiles[p.ID] = p
	return nil
}

func (s *fakeProfileStore) get(id string) store.ProfileRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profiles[id]
}

type fakeSubFetcher struct {
	mu      sync.Mutex
	calls   []string
	etags   []string
	handler func(rawURL, etag, ua string) (FetchResult, error)
}

func (f *fakeSubFetcher) Fetch(_ context.Context, rawURL, etag, ua string) (FetchResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, rawURL)
	f.etags = append(f.etags, etag)
	fn := f.handler
	f.mu.Unlock()
	return fn(rawURL, etag, ua)
}

func (f *fakeSubFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func passthroughEnc(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil }

func TestSchedulerDueRefresh304AndDisabled(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	fs := newFakeProfileStore(
		store.ProfileRecord{
			ID:                "p-active",
			Name:              "Active Remote",
			Kind:              store.ProfileKindRemote,
			URLEnc:            []byte("https://example.com/sub?token=secret123"),
			UpdateIntervalMin: 60,
			ETag:              `"etag-v1"`,
			LastUpdatedAt:     now.Add(-61 * time.Minute),
			Active:            true,
			ContentYAMLEnc:    []byte("mixed-port: 7897\n# old\n"),
		},
		store.ProfileRecord{
			ID:                "p-fresh",
			Name:              "Not Due",
			Kind:              store.ProfileKindRemote,
			URLEnc:            []byte("https://example.com/fresh"),
			UpdateIntervalMin: 60,
			LastUpdatedAt:     now.Add(-10 * time.Minute),
		},
		store.ProfileRecord{
			ID:                "p-manual",
			Name:              "Manual Remote",
			Kind:              store.ProfileKindRemote,
			URLEnc:            []byte("https://example.com/manual"),
			UpdateIntervalMin: 0,
		},
		store.ProfileRecord{
			ID:                "p-local",
			Name:              "Local Profile",
			Kind:              store.ProfileKindLocal,
			UpdateIntervalMin: 5,
		},
	)

	var mode string
	fetcher := &fakeSubFetcher{
		handler: func(rawURL, etag, ua string) (FetchResult, error) {
			if mode == "304" {
				return FetchResult{
					NotModified: true,
					StatusCode:  304,
					ETag:        etag,
					FetchedAt:   now,
				}, nil
			}
			return FetchResult{
				Body:       []byte("mixed-port: 7897\n# new\n"),
				ETag:       `"etag-v2"`,
				StatusCode: 200,
				Userinfo:   Userinfo{UploadBytes: 10, DownloadBytes: 20, TotalBytes: 100},
				FetchedAt:  now,
			}, nil
		},
	}

	var reloaded []string
	sched := NewScheduler(SchedulerOptions{
		Store:         fs,
		Fetcher:       fetcher,
		DecryptFn:     passthroughEnc,
		EncryptFn:     passthroughEnc,
		CheckInterval: 5 * time.Minute,
		NowFn:         func() time.Time { return now },
		OnActiveUpdated: func(_ context.Context, profileID string) error {
			reloaded = append(reloaded, profileID)
			return nil
		},
	})

	// 1. Due refresh fetches new content, persists encrypted bytes, and invokes OnActiveUpdated.
	mode = "200"
	if err := sched.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow 200: %v", err)
	}
	if fetcher.callCount() != 1 {
		t.Fatalf("expected exactly 1 fetch, got %d", fetcher.callCount())
	}
	rec := fs.get("p-active")
	if string(rec.ContentYAMLEnc) != "mixed-port: 7897\n# new\n" || rec.ETag != `"etag-v2"` || rec.TotalBytes != 100 {
		t.Fatalf("unexpected updated record: %+v", rec)
	}
	if len(reloaded) != 1 || reloaded[0] != "p-active" {
		t.Fatalf("expected OnActiveUpdated([p-active]), got %v", reloaded)
	}

	// 2. 304 NotModified updates last_updated_at only and skips OnActiveUpdated.
	now = now.Add(61 * time.Minute)
	mode = "304"
	if err := sched.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow 304: %v", err)
	}
	rec = fs.get("p-active")
	if !rec.LastUpdatedAt.Equal(now) || rec.ETag != `"etag-v2"` {
		t.Fatalf("expected 304 to advance LastUpdatedAt to %v, got %+v", now, rec)
	}
	if len(reloaded) != 1 {
		t.Fatalf("expected 304 to skip OnActiveUpdated, got %v", reloaded)
	}

	// 3. Disabled scheduler performs zero fetches on TriggerNow.
	callsBeforeDisable := fetcher.callCount()
	now = now.Add(120 * time.Minute)
	sched.SetEnabled(false)
	if sched.Enabled() {
		t.Fatal("expected Enabled() == false")
	}
	if err := sched.TriggerNow(context.Background()); err != nil {
		t.Fatalf("TriggerNow disabled: %v", err)
	}
	if fetcher.callCount() != callsBeforeDisable {
		t.Fatalf("expected no fetch when disabled, got %d (was %d)", fetcher.callCount(), callsBeforeDisable)
	}
}

func TestSchedulerFailurePreservesOldConfigAndRedactsError(t *testing.T) {
	now := time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC)
	const oldYAML = "mixed-port: 7897\n# working\n"
	fs := newFakeProfileStore(store.ProfileRecord{
		ID:                "p1",
		Name:              "Active",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte("https://example.com/sub?token=supersecret99"),
		UpdateIntervalMin: 30,
		ETag:              `"old"`,
		Active:            true,
		ContentYAMLEnc:    []byte(oldYAML),
	})

	// Case A: Fetch fails with sensitive URL/token -> keep old config, record redacted last_error.
	fetcher := &fakeSubFetcher{
		handler: func(rawURL, etag, ua string) (FetchResult, error) {
			return FetchResult{}, errors.New("GET https://example.com/sub?token=supersecret99: timeout")
		},
	}
	sched := NewScheduler(SchedulerOptions{
		Store:     fs,
		Fetcher:   fetcher,
		DecryptFn: passthroughEnc,
		EncryptFn: passthroughEnc,
		NowFn:     func() time.Time { return now },
	})

	if err := sched.TriggerNow(context.Background()); err == nil {
		t.Fatal("expected error from failed fetch")
	}
	rec := fs.get("p1")
	if string(rec.ContentYAMLEnc) != oldYAML || rec.ETag != `"old"` {
		t.Fatalf("expected old config preserved on fetch error, got %+v", rec)
	}
	if rec.LastError == "" || strings.Contains(rec.LastError, "supersecret99") {
		t.Fatalf("expected redacted non-empty last_error, got %q", rec.LastError)
	}

	// Case B: Fetch succeeds but OnActiveUpdated (compile/reload) fails -> restore old stored YAML & ETag.
	fetcher.handler = func(rawURL, etag, ua string) (FetchResult, error) {
		return FetchResult{
			Body:       []byte("broken: yaml\n"),
			ETag:       `"new-bad"`,
			StatusCode: 200,
			FetchedAt:  now,
		}, nil
	}
	sched2 := NewScheduler(SchedulerOptions{
		Store:     fs,
		Fetcher:   fetcher,
		DecryptFn: passthroughEnc,
		EncryptFn: passthroughEnc,
		NowFn:     func() time.Time { return now },
		OnActiveUpdated: func(context.Context, string) error {
			return errors.New("preflight failed Authorization: Bearer mysecrettoken")
		},
	})
	if err := sched2.TriggerNow(context.Background()); err == nil {
		t.Fatal("expected error from failed reload")
	}
	rec = fs.get("p1")
	if string(rec.ContentYAMLEnc) != oldYAML || rec.ETag != `"old"` {
		t.Fatalf("expected old YAML/ETag restored on reload failure, got body=%q etag=%q", string(rec.ContentYAMLEnc), rec.ETag)
	}
	if rec.LastError == "" || strings.Contains(rec.LastError, "mysecrettoken") {
		t.Fatalf("expected redacted reload last_error, got %q", rec.LastError)
	}
}
