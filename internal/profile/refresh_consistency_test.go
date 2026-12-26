package profile

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"starline/internal/store"
)

func TestSchedulerDropsResponsesFromEditedSource(t *testing.T) {
	for _, edit := range []string{"url", "user_agent"} {
		for _, response := range []string{"200", "304", "error"} {
			t.Run(edit+"/"+response, func(t *testing.T) {
				rec := store.ProfileRecord{ID: "p", Kind: store.ProfileKindRemote, URLEnc: []byte("url1"), UserAgent: "ua1", Active: true, UpdateIntervalMin: 1}
				st := &getterFakeStore{records: map[string]store.ProfileRecord{"p": rec}}
				sched := NewScheduler(SchedulerOptions{
					Store: st, EncryptFn: passthroughEnc, DecryptFn: passthroughEnc,
					Fetcher: hookFetcher{fn: func(context.Context, string, string, string) (FetchResult, error) {
						if edit == "url" {
							rec.URLEnc = []byte("url2")
						} else {
							rec.UserAgent = "ua2"
						}
						st.records["p"] = rec
						if response == "error" {
							return FetchResult{}, errors.New("old source failed")
						}
						return FetchResult{Body: []byte("stale"), NotModified: response == "304", ETag: "stale"}, nil
					}},
					ValidateAndApplyActiveWithCommit: func(context.Context, string, []byte, func(context.Context) error) error {
						t.Fatal("applied stale response")
						return nil
					},
				})
				if err := sched.TriggerNow(context.Background()); err != nil || st.upserts != 0 || sched.inBackoff("p", time.Now()) {
					t.Fatalf("stale result affected new source: err=%v upserts=%d backoff=%v", err, st.upserts, sched.backoff)
				}
			})
		}
	}
}

// Simulate activation winning the coordinator immediately after the download.
type switchOnLock struct {
	sync.Mutex
	beforeLock func()
}

func (l *switchOnLock) Lock() {
	l.beforeLock()
	l.Mutex.Lock()
}

func TestSchedulerRechecksActivationUnderCoordinator(t *testing.T) {
	for _, active := range []bool{true, false} {
		rec := store.ProfileRecord{ID: "p", Kind: store.ProfileKindRemote, URLEnc: []byte("source"), Active: !active, UpdateIntervalMin: 1}
		st := &getterFakeStore{records: map[string]store.ProfileRecord{"p": rec}}
		downloaded, applied := false, false
		lock := &switchOnLock{beforeLock: func() {
			if !downloaded {
				t.Fatal("apply lock acquired before download")
			}
			rec.Active = active
			st.records["p"] = rec
		}}
		sched := NewScheduler(SchedulerOptions{
			Store: st, EncryptFn: passthroughEnc, DecryptFn: passthroughEnc, ApplyLocker: lock,
			Fetcher: hookFetcher{fn: func(context.Context, string, string, string) (FetchResult, error) {
				downloaded = true
				return FetchResult{Body: []byte("fresh"), LastModified: "lm"}, nil
			}},
			ValidateAndApplyActiveWithCommit: func(ctx context.Context, _ string, _ []byte, commit func(context.Context) error) error {
				if lock.TryLock() {
					lock.Unlock()
					t.Fatal("not holding coordinator during active reload")
				}
				applied = true
				return commit(ctx)
			},
		})
		if err := sched.TriggerNow(context.Background()); err != nil {
			t.Fatal(err)
		}
		got := st.records["p"]
		if applied != active || got.Active != active || string(got.ContentYAMLEnc) != "fresh" {
			t.Fatalf("active=%v applied=%v stored=%+v", active, applied, got)
		}
		if sched.getLastModified(got) != "lm" {
			t.Fatal("lost validator for current source")
		}
		got.UserAgent = "changed"
		if sched.getLastModified(got) != "" {
			t.Fatal("reused validator across different user agents")
		}
	}
}
