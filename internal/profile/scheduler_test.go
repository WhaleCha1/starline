package profile

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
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

func TestSchedulerBackoffAndSuccessReset(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	fs := newFakeProfileStore(store.ProfileRecord{
		ID:                "p1",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte("https://example.com/sub"),
		UpdateIntervalMin: 5,
		ContentYAMLEnc:    []byte("old"),
	})

	shouldFail := true
	fetcher := &fakeSubFetcher{
		handler: func(rawURL, etag, ua string) (FetchResult, error) {
			if shouldFail {
				return FetchResult{}, errors.New("temporary failure")
			}
			return FetchResult{Body: []byte("new"), StatusCode: 200, FetchedAt: now}, nil
		},
	}
	sched := NewScheduler(SchedulerOptions{
		Store:        fs,
		Fetcher:      fetcher,
		DecryptFn:    passthroughEnc,
		EncryptFn:    passthroughEnc,
		StartupDelay: -1,
		NowFn:        func() time.Time { return now },
	})
	sched.backoffJitterFn = func(d time.Duration) time.Duration { return d }

	wantSteps := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, time.Hour, time.Hour}
	for i, step := range wantSteps {
		before := fetcher.callCount()
		_ = sched.TriggerNow(context.Background())
		if fetcher.callCount() != before+1 {
			t.Fatalf("failure %d: expected fetch attempt, got %d", i+1, fetcher.callCount()-before)
		}
		// 1 second before retryAt -> skipped.
		now = now.Add(step - time.Second)
		_ = sched.TriggerNow(context.Background())
		if fetcher.callCount() != before+1 {
			t.Fatalf("failure %d: expected skip before %v backoff elapsed", i+1, step)
		}
		// Advance to exact retryAt.
		now = now.Add(time.Second)
	}

	// Next attempt succeeds -> clears backoff.
	shouldFail = false
	if err := sched.TriggerNow(context.Background()); err != nil {
		t.Fatalf("expected recovery success, got %v", err)
	}
	sched.mu.Lock()
	_, exists := sched.backoff["p1"]
	sched.mu.Unlock()
	if exists {
		t.Fatal("expected backoff cleared after successful refresh")
	}

	// Verify default ±10% jitter stays in bounds.
	for i := 0; i < 50; i++ {
		j := jitterBackoffTenPercent(10 * time.Minute)
		if j < 9*time.Minute || j > 11*time.Minute {
			t.Fatalf("jitter out of [9m,11m] range: %v", j)
		}
	}
}

func TestSchedulerFastStopCancelsInFlightFetch(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	fs := newFakeProfileStore(store.ProfileRecord{
		ID:                "p-hang",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte("https://example.com/hang"),
		UpdateIntervalMin: 5,
		ContentYAMLEnc:    []byte("old"),
	})

	started := make(chan struct{})
	var ctxCanceled atomic.Bool
	fetcher := &blockingFetcher{
		fn: func(ctx context.Context) (FetchResult, error) {
			close(started)
			<-ctx.Done()
			ctxCanceled.Store(true)
			return FetchResult{}, ctx.Err()
		},
	}

	sched := NewScheduler(SchedulerOptions{
		Store:         fs,
		Fetcher:       fetcher,
		DecryptFn:     passthroughEnc,
		EncryptFn:     passthroughEnc,
		CheckInterval: time.Hour,
		StartupDelay:  10 * time.Millisecond,
		NowFn:         func() time.Time { return now },
	})
	sched.Start(context.Background())

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("startup catchup check never started")
	}

	stopStart := time.Now()
	sched.Stop()
	if elapsed := time.Since(stopStart); elapsed > 500*time.Millisecond {
		t.Fatalf("Stop() took too long: %v", elapsed)
	}
	if !ctxCanceled.Load() {
		t.Fatal("expected in-flight fetch context to be cancelled by Stop()")
	}
}

type blockingFetcher struct {
	fn func(ctx context.Context) (FetchResult, error)
}

func (b *blockingFetcher) Fetch(ctx context.Context, _, _, _ string) (FetchResult, error) {
	return b.fn(ctx)
}

func TestSchedulerValidateAndApplyActiveBeforePersist(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	oldTime := now.Add(-2 * time.Hour)
	fs := newFakeProfileStore(store.ProfileRecord{
		ID:                "p-active",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte("https://example.com/sub"),
		UpdateIntervalMin: 60,
		ETag:              `"v1"`,
		LastUpdatedAt:     oldTime,
		Active:            true,
		ContentYAMLEnc:    []byte("old-yaml"),
	})

	fetcher := &fakeSubFetcher{
		handler: func(rawURL, etag, ua string) (FetchResult, error) {
			return FetchResult{
				Body:       []byte("bad-yaml"),
				ETag:       `"v2"`,
				StatusCode: 200,
				FetchedAt:  now,
			}, nil
		},
	}

	sawOldInStoreDuringApply := false
	sched := NewScheduler(SchedulerOptions{
		Store:        fs,
		Fetcher:      fetcher,
		DecryptFn:    passthroughEnc,
		EncryptFn:    passthroughEnc,
		StartupDelay: -1,
		NowFn:        func() time.Time { return now },
		ValidateAndApplyActive: func(_ context.Context, id string, body []byte) error {
			rec := fs.get(id)
			sawOldInStoreDuringApply = string(rec.ContentYAMLEnc) == "old-yaml" && rec.ETag == `"v1"`
			if string(body) == "bad-yaml" {
				return errors.New("compile failed")
			}
			return nil
		},
	})

	if err := sched.TriggerNow(context.Background()); err == nil {
		t.Fatal("expected ValidateAndApplyActive failure")
	}
	if !sawOldInStoreDuringApply {
		t.Fatal("expected store to still hold old YAML/ETag when ValidateAndApplyActive ran")
	}
	rec := fs.get("p-active")
	if string(rec.ContentYAMLEnc) != "old-yaml" || rec.ETag != `"v1"` || !rec.LastUpdatedAt.Equal(oldTime) {
		t.Fatalf("expected old record and LastUpdatedAt preserved, got %+v", rec)
	}
	if rec.LastError == "" {
		t.Fatal("expected LastError recorded")
	}
}

func TestSchedulerOnActiveUpdatedFailureDoesNotAdvanceLastUpdatedAt(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	oldTime := now.Add(-2 * time.Hour)
	fs := newFakeProfileStore(store.ProfileRecord{
		ID:                "p1",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte("https://example.com/sub"),
		UpdateIntervalMin: 60,
		ETag:              `"old"`,
		TotalBytes:        50,
		LastUpdatedAt:     oldTime,
		Active:            true,
		ContentYAMLEnc:    []byte("old-yaml"),
	})

	fetcher := &fakeSubFetcher{
		handler: func(rawURL, etag, ua string) (FetchResult, error) {
			return FetchResult{
				Body:       []byte("new-bad-yaml"),
				ETag:       `"new"`,
				StatusCode: 200,
				Userinfo:   Userinfo{TotalBytes: 999},
				FetchedAt:  now,
			}, nil
		},
	}

	sched := NewScheduler(SchedulerOptions{
		Store:        fs,
		Fetcher:      fetcher,
		DecryptFn:    passthroughEnc,
		EncryptFn:    passthroughEnc,
		StartupDelay: -1,
		NowFn:        func() time.Time { return now },
		OnActiveUpdated: func(context.Context, string) error {
			return errors.New("reload failed")
		},
	})

	if err := sched.TriggerNow(context.Background()); err == nil {
		t.Fatal("expected OnActiveUpdated failure")
	}
	rec := fs.get("p1")
	if string(rec.ContentYAMLEnc) != "old-yaml" || rec.ETag != `"old"` || rec.TotalBytes != 50 || !rec.LastUpdatedAt.Equal(oldTime) {
		t.Fatalf("rollback must restore old YAML, ETag, userinfo, and LastUpdatedAt; got %+v", rec)
	}
}

func TestSchedulerProfileLocksAndRefcountCleanup(t *testing.T) {
	sched := NewScheduler(SchedulerOptions{StartupDelay: -1})

	unlock1, ok := sched.TryLockProfile("p1")
	if !ok {
		t.Fatal("expected first TryLockProfile(p1) to succeed")
	}
	if _, ok2 := sched.TryLockProfile("p1"); ok2 {
		t.Fatal("expected second TryLockProfile(p1) to fail while held")
	}
	unlockOther, okOther := sched.TryLockProfile("p2")
	if !okOther {
		t.Fatal("expected TryLockProfile(p2) to succeed independently")
	}
	unlockOther()
	unlock1()

	// LockProfile blocks until previous holder releases and cleans up entry afterwards.
	done := make(chan struct{})
	unlockA := sched.LockProfile("p3")
	go func() {
		unlockB := sched.LockProfile("p3")
		unlockB()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("LockProfile(p3) should block while already held")
	case <-time.After(20 * time.Millisecond):
	}
	unlockA()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("LockProfile(p3) did not unblock after release")
	}

	sched.profileLocksMu.Lock()
	remaining := len(sched.profileLocks)
	sched.profileLocksMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected 0 leaked profile lock entries, got %d", remaining)
	}
}

type fakeConditionalFetcher struct {
	mu           sync.Mutex
	calls        int
	lastModified []string
	handler      func(rawURL, etag, lastModified, ua string) (FetchResult, error)
}

func (f *fakeConditionalFetcher) Fetch(_ context.Context, rawURL, etag, ua string) (FetchResult, error) {
	return FetchResult{}, errors.New("Fetch should not be called when ConditionalFetcher is implemented")
}

func (f *fakeConditionalFetcher) FetchConditional(_ context.Context, rawURL, etag, lastModified, ua string) (FetchResult, error) {
	f.mu.Lock()
	f.calls++
	f.lastModified = append(f.lastModified, lastModified)
	fn := f.handler
	f.mu.Unlock()
	return fn(rawURL, etag, lastModified, ua)
}

func TestSchedulerUsesConditionalFetcherWhenAvailable(t *testing.T) {
	const lm1 = "Wed, 24 Dec 2026 12:00:00 GMT"
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	fs := newFakeProfileStore(store.ProfileRecord{
		ID:                "p-cond",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte("https://example.com/sub"),
		UpdateIntervalMin: 30,
		ContentYAMLEnc:    []byte("old"),
	})

	step := 0
	cf := &fakeConditionalFetcher{
		handler: func(rawURL, etag, lm, ua string) (FetchResult, error) {
			step++
			switch step {
			case 1:
				return FetchResult{
					Body:         []byte("v1"),
					ETag:         `"e1"`,
					LastModified: lm1,
					StatusCode:   200,
					FetchedAt:    now,
				}, nil
			case 2:
				return FetchResult{
					NotModified:  true,
					ETag:         etag,
					LastModified: lm,
					StatusCode:   304,
					FetchedAt:    now,
				}, nil
			default:
				// 200 without Last-Modified clears stored validator.
				return FetchResult{
					Body:       []byte("v2"),
					StatusCode: 200,
					FetchedAt:  now,
				}, nil
			}
		},
	}

	sched := NewScheduler(SchedulerOptions{
		Store:        fs,
		Fetcher:      cf,
		DecryptFn:    passthroughEnc,
		EncryptFn:    passthroughEnc,
		StartupDelay: -1,
		NowFn:        func() time.Time { return now },
	})

	for i := 0; i < 4; i++ {
		if err := sched.TriggerNow(context.Background()); err != nil {
			t.Fatalf("TriggerNow #%d: %v", i+1, err)
		}
		now = now.Add(31 * time.Minute)
	}

	cf.mu.Lock()
	gotLM := append([]string(nil), cf.lastModified...)
	cf.mu.Unlock()
	wantLM := []string{"", lm1, lm1, ""}
	if len(gotLM) != len(wantLM) {
		t.Fatalf("got Last-Modified sequence %v, want %v", gotLM, wantLM)
	}
	for i := range wantLM {
		if gotLM[i] != wantLM[i] {
			t.Fatalf("call %d Last-Modified = %q, want %q (all=%v)", i+1, gotLM[i], wantLM[i], gotLM)
		}
	}
}
