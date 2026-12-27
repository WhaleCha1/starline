package profile

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"starline/internal/netguard"
	"starline/internal/store"
)

type subscriptionTransport func(*http.Request) *http.Response

func (rt subscriptionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return rt(r), nil
}

func TestSubscriptionResponseValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		wantOK bool
	}{
		{"inline", 200, validSubscriptionYAML, true},
		{"http provider", 200, "proxies: []\nproxy-providers: {pool: {type: http, url: 'https://example.org/p'}}", true},
		{"file provider", 200, "proxy-providers: {pool: {type: file, path: ./nodes.yaml}}", true},
		{"inline provider", 200, "proxy-providers: {pool: {type: inline, payload: [{name: A, type: ss}]}}", true},
		{"merged", 200, "node: &node {type: ss, name: A}\nproxies: [{<<: *node}]", true},
		{"empty", 200, "", false},
		{"html", 200, "<html>private-response</html>", false},
		{"subscription expired", 200, `{"code":401,"message":"private-response"}`, false},
		{"invalid yaml", 200, "proxies: [private-response", false},
		{"empty sources", 200, "proxies: []\nproxy-providers: {}", false},
		{"missing type", 200, "proxies: [{name: private-response}]", false},
		{"missing source", 200, "proxy-providers: {pool: {type: http}}", false},
		{"partial", 206, validSubscriptionYAML, false},
		{"unconditional not modified", 304, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFetcher(netguard.Options{}, 0)
			f.client.Transport = subscriptionTransport(func(*http.Request) *http.Response {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}
			})
			got, err := f.Fetch(t.Context(), "https://example.org/private-path", "", "")
			if tc.wantOK {
				if err != nil || string(got.Body) != tc.body {
					t.Fatalf("subscription rejected or rewritten: %v", err)
				}
			} else if err == nil || len(got.Body) != 0 || got.NotModified || strings.Contains(err.Error(), "private-") {
				t.Fatal("invalid subscription returned data or leaked private input")
			}
		})
	}
}

func TestScheduledInvalidResponsePreservesSubscription(t *testing.T) {
	f := NewFetcher(netguard.Options{}, 0)
	f.client.Transport = subscriptionTransport(func(r *http.Request) *http.Response {
		if r.Header.Get("If-None-Match") != "old" {
			t.Error("missing validator")
		}
		header := make(http.Header)
		header.Set("ETag", "incorrect")
		header.Set("Subscription-Userinfo", "total=999")
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader("error: private-response"))}
	})
	for _, active := range []bool{true, false} {
		old := store.ProfileRecord{
			ID: "p", Kind: store.ProfileKindRemote, Active: active, URLEnc: []byte("https://example.org/private-path"),
			ContentYAMLEnc: []byte(validSubscriptionYAML), ETag: "old", TotalBytes: 100, LastUpdatedAt: time.Now().Add(-time.Hour), UpdateIntervalMin: 1,
		}
		fs := newFakeProfileStore(old)
		s := NewScheduler(SchedulerOptions{
			Store: fs, Fetcher: f, DecryptFn: passthroughEnc, EncryptFn: passthroughEnc,
			ValidateAndApplyActive: func(context.Context, string, []byte) error { t.Error("invalid subscription applied"); return nil },
		})
		if err := s.TriggerNow(t.Context()); err == nil {
			t.Fatal("expected a failed refresh")
		}
		got := fs.get(old.ID)
		if got.LastError == "" || strings.Contains(got.LastError, "private-") || !got.SameSubscriptionSource(old) ||
			string(got.ContentYAMLEnc) != validSubscriptionYAML || got.ETag != old.ETag || got.TotalBytes != old.TotalBytes ||
			!got.LastUpdatedAt.Equal(old.LastUpdatedAt) || got.Active != active {
			t.Fatal("invalid response replaced data, changed source or leaked content")
		}
	}
}

func TestScheduledEmptyCacheDropsValidators(t *testing.T) {
	rec := store.ProfileRecord{ID: "empty", Kind: store.ProfileKindRemote, URLEnc: []byte("https://example.org/sub"), ETag: "stale", UpdateIntervalMin: 1}
	fs := newFakeProfileStore(rec)
	f := &fakeConditionalFetcher{handler: func(_, etag, lm, _ string) (FetchResult, error) {
		if etag != "" || lm != "" {
			t.Error("sent validators for an empty cache")
		}
		return FetchResult{Body: []byte(validSubscriptionYAML)}, nil
	}}
	s := NewScheduler(SchedulerOptions{Store: fs, Fetcher: f, DecryptFn: passthroughEnc, EncryptFn: passthroughEnc})
	s.setLastModified(rec, "old")
	if err := s.TriggerNow(t.Context()); err != nil || string(fs.get(rec.ID).ContentYAMLEnc) != validSubscriptionYAML {
		t.Fatalf("failed to fill cache: %v", err)
	}
}

func TestScheduledDisableDuringDownload(t *testing.T) {
	for _, scope := range []string{"global", "profile"} {
		for _, response := range []string{"new", "304", "error"} {
			t.Run(scope+"/"+response, func(t *testing.T) {
				old := store.ProfileRecord{ID: "p", Kind: store.ProfileKindRemote, URLEnc: []byte("https://example.org/sub"), ContentYAMLEnc: []byte(validSubscriptionYAML), ETag: "old", Active: true, UpdateIntervalMin: 1}
				fs := &getterFakeStore{records: map[string]store.ProfileRecord{old.ID: old}}
				var s *Scheduler
				f := hookFetcher{fn: func(context.Context, string, string, string) (FetchResult, error) {
					if scope == "global" {
						s.SetEnabled(false)
					} else {
						old.UpdateIntervalMin = 0
						fs.records[old.ID] = old
					}
					if response == "error" {
						return FetchResult{}, io.ErrUnexpectedEOF
					}
					return FetchResult{NotModified: response == "304", Body: []byte(validSubscriptionYAML + "# new"), ETag: "new"}, nil
				}}
				s = NewScheduler(SchedulerOptions{Store: fs, Fetcher: f, DecryptFn: passthroughEnc, EncryptFn: passthroughEnc, ValidateAndApplyActive: func(context.Context, string, []byte) error { t.Fatal("disabled update applied"); return nil }})
				if err := s.TriggerNow(t.Context()); err != nil || fs.upserts != 0 || s.inBackoff(old.ID, time.Now()) {
					t.Fatalf("disabled refresh changed state: %v", err)
				}
			})
		}
	}
}

func TestScheduledUnchangedOnlyUpdatesMetadata(t *testing.T) {
	for _, tc := range []struct {
		name             string
		notModified      bool
		etag, lm         string
		wantETag, wantLM string
	}{
		{"same bytes no validators", false, "", "", "", ""},
		{"same bytes new validators", false, "new", "today", "new", "today"},
		{"304 missing validators", true, "", "", "old", "yesterday"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			rec := store.ProfileRecord{ID: "p", Kind: store.ProfileKindRemote, Active: true, URLEnc: []byte("https://example.org/sub"), ETag: "old", UpdateIntervalMin: 1, LastError: "prior", ContentYAMLEnc: []byte("encrypted"), UpdatedAt: now.Add(-time.Hour)}
			fs := newFakeProfileStore(rec)
			f := &fakeConditionalFetcher{handler: func(_, etag, lm, _ string) (FetchResult, error) {
				if etag != "old" || lm != "yesterday" {
					t.Fatal("missing request validators")
				}
				res := FetchResult{NotModified: tc.notModified, ETag: tc.etag, LastModified: tc.lm, FetchedAt: now, Userinfo: Userinfo{TotalBytes: 10}}
				if !tc.notModified {
					res.Body = []byte(validSubscriptionYAML)
				}
				return res, nil
			}}
			s := NewScheduler(SchedulerOptions{Store: fs, Fetcher: f,
				DecryptFn: func(b []byte) ([]byte, error) {
					if string(b) == "encrypted" {
						if tc.notModified {
							t.Fatal("304 decrypted the cached profile")
						}
						return []byte(validSubscriptionYAML), nil
					}
					return b, nil
				},
				EncryptFn:              func([]byte) ([]byte, error) { t.Fatal("re-encrypted unchanged YAML"); return nil, nil },
				ValidateAndApplyActive: func(context.Context, string, []byte) error { t.Fatal("reloaded unchanged YAML"); return nil },
			})
			s.setLastModified(rec, "yesterday")
			if err := s.TriggerNow(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := fs.get(rec.ID)
			if got.ETag != tc.wantETag || s.getLastModified(got) != tc.wantLM || !got.LastUpdatedAt.Equal(now) || got.TotalBytes != 10 || got.LastError != "" || !got.UpdatedAt.Equal(rec.UpdatedAt) || string(got.ContentYAMLEnc) != "encrypted" {
				t.Fatal("unchanged response did not preserve content and update metadata")
			}
		})
	}
}
