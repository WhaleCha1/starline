package profile

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"starline/internal/redact"
	"starline/internal/store"
)

// DefaultSchedulerCheckInterval is the default polling interval for background subscription refreshes.
const DefaultSchedulerCheckInterval = 5 * time.Minute

// ProfileStore is the narrow persistence contract required by Scheduler.
// *store.Store satisfies this interface directly.
type ProfileStore interface {
	ListProfiles(ctx context.Context) ([]store.ProfileRecord, error)
	UpsertProfile(ctx context.Context, p store.ProfileRecord) error
}

// SubscriptionFetcher is the narrow HTTP fetch contract required by Scheduler.
// *Fetcher satisfies this interface directly.
type SubscriptionFetcher interface {
	Fetch(ctx context.Context, rawURL, etag, userAgent string) (FetchResult, error)
}

// SchedulerOptions configures automatic background subscription refresh.
type SchedulerOptions struct {
	Store           ProfileStore
	Fetcher         SubscriptionFetcher
	DecryptFn       func([]byte) ([]byte, error)
	EncryptFn       func([]byte) ([]byte, error)
	OnActiveUpdated func(ctx context.Context, profileID string) error
	CheckInterval   time.Duration
	Enabled         *bool // Optional initial enabled state; defaults to true when nil.
	NowFn           func() time.Time
	Logger          func(level, msg string)
}

// Scheduler periodically refreshes due remote subscriptions using ETag conditional GETs.
// When the active profile receives new content, OnActiveUpdated is called to compile,
// preflight, and atomically reload the kernel; failures preserve the previous working
// configuration and record a redacted last_error.
type Scheduler struct {
	opts SchedulerOptions

	mu      sync.Mutex
	enabled bool
	running bool
	stopCh  chan struct{}
	doneCh  chan struct{}

	runMu sync.Mutex
}

// NewScheduler creates a background subscription refresh Scheduler.
func NewScheduler(opts SchedulerOptions) *Scheduler {
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = DefaultSchedulerCheckInterval
	}
	if opts.NowFn == nil {
		opts.NowFn = func() time.Time { return time.Now().UTC() }
	}
	enabled := true
	if opts.Enabled != nil {
		enabled = *opts.Enabled
	}
	return &Scheduler{
		opts:    opts,
		enabled: enabled,
	}
}

// Enabled returns whether automatic refreshes are currently enabled.
func (s *Scheduler) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// SetEnabled dynamically enables or disables scheduled and triggered refreshes.
func (s *Scheduler) SetEnabled(enabled bool) {
	s.mu.Lock()
	s.enabled = enabled
	s.mu.Unlock()
}

// Start launches the background polling loop (idempotent until Stop or ctx cancellation).
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	s.running = true
	s.stopCh = stopCh
	s.doneCh = doneCh
	interval := s.opts.CheckInterval
	s.mu.Unlock()

	go s.loop(ctx, interval, stopCh, doneCh)
}

// Stop terminates the background polling loop and waits for it to exit.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	stopCh := s.stopCh
	doneCh := s.doneCh
	s.running = false
	s.stopCh = nil
	s.doneCh = nil
	s.mu.Unlock()

	close(stopCh)
	<-doneCh
}

// TriggerNow executes one refresh cycle synchronously if the scheduler is enabled.
func (s *Scheduler) TriggerNow(ctx context.Context) error {
	if !s.Enabled() {
		return nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.runOnceLocked(ctx)
}

func (s *Scheduler) loop(ctx context.Context, interval time.Duration, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-ticker.C:
			if !s.Enabled() {
				continue
			}
			if !s.runMu.TryLock() {
				continue
			}
			_ = s.runOnceLocked(ctx)
			s.runMu.Unlock()
		}
	}
}

func (s *Scheduler) runOnceLocked(ctx context.Context) error {
	if !s.Enabled() {
		return nil
	}
	if s.opts.Store == nil || s.opts.Fetcher == nil || s.opts.DecryptFn == nil || s.opts.EncryptFn == nil {
		return errors.New("profile scheduler dependencies are incomplete")
	}

	profiles, err := s.opts.Store.ListProfiles(ctx)
	if err != nil {
		s.logf("warn", "list profiles for scheduled refresh failed: %s", redact.Text(err.Error()))
		return err
	}

	now := s.opts.NowFn().UTC()
	var firstErr error
	recordErr := func(e error) {
		if firstErr == nil {
			firstErr = e
		}
	}

	for _, rec := range profiles {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.Enabled() {
			return nil
		}
		if rec.Kind != store.ProfileKindRemote || rec.UpdateIntervalMin <= 0 || len(rec.URLEnc) == 0 {
			continue
		}
		interval := time.Duration(rec.UpdateIntervalMin) * time.Minute
		if !rec.LastUpdatedAt.IsZero() && now.Sub(rec.LastUpdatedAt) < interval {
			continue
		}
		if err := s.refreshOne(ctx, rec, now); err != nil {
			recordErr(err)
		}
	}
	return firstErr
}

func (s *Scheduler) refreshOne(ctx context.Context, rec store.ProfileRecord, now time.Time) error {
	rawURL, err := s.opts.DecryptFn(rec.URLEnc)
	if err != nil {
		msg := redact.Text("decrypt subscription URL: " + err.Error())
		rec.LastError = msg
		_ = s.opts.Store.UpsertProfile(ctx, rec)
		s.logf("warn", "profile %s refresh failed: %s", rec.ID, msg)
		return errors.New(msg)
	}

	fres, ferr := s.opts.Fetcher.Fetch(ctx, string(rawURL), rec.ETag, rec.UserAgent)
	if ferr != nil {
		msg := sanitizeFetchErr(string(rawURL), ferr)
		rec.LastError = msg
		_ = s.opts.Store.UpsertProfile(ctx, rec)
		s.logf("warn", "profile %s refresh failed: %s", rec.ID, msg)
		return errors.New(msg)
	}

	fetchedAt := fres.FetchedAt.UTC()
	if fetchedAt.IsZero() {
		fetchedAt = now
	}

	applyUserinfo(&rec, fres.Userinfo)

	if fres.NotModified {
		if fres.ETag != "" {
			rec.ETag = fres.ETag
		}
		rec.LastUpdatedAt = fetchedAt
		rec.LastError = ""
		if err := s.opts.Store.UpsertProfile(ctx, rec); err != nil {
			s.logf("warn", "profile %s 304 metadata save failed: %s", rec.ID, redact.Text(err.Error()))
			return err
		}
		s.logf("info", "profile %s not modified (304); skipped reload", rec.ID)
		return nil
	}

	if len(fres.Body) == 0 {
		msg := "fetched subscription body is empty; keeping previous config"
		rec.LastError = msg
		_ = s.opts.Store.UpsertProfile(ctx, rec)
		s.logf("warn", "profile %s %s", rec.ID, msg)
		return errors.New(msg)
	}

	encBody, err := s.opts.EncryptFn(fres.Body)
	if err != nil {
		msg := redact.Text("encrypt fetched profile YAML: " + err.Error())
		rec.LastError = msg
		_ = s.opts.Store.UpsertProfile(ctx, rec)
		s.logf("warn", "profile %s refresh failed: %s", rec.ID, msg)
		return errors.New(msg)
	}

	prev := rec
	rec.ContentYAMLEnc = encBody
	rec.ETag = fres.ETag
	rec.LastUpdatedAt = fetchedAt
	rec.LastError = ""
	if err := s.opts.Store.UpsertProfile(ctx, rec); err != nil {
		s.logf("warn", "profile %s save failed: %s", rec.ID, redact.Text(err.Error()))
		return err
	}

	if rec.Active && s.opts.OnActiveUpdated != nil {
		if actErr := s.opts.OnActiveUpdated(ctx, rec.ID); actErr != nil {
			msg := redact.Text(actErr.Error())
			// Restore previous stored YAML and ETag so restarts stay on the last working config.
			prev.LastUpdatedAt = fetchedAt
			prev.LastError = msg
			_ = s.opts.Store.UpsertProfile(ctx, prev)
			s.logf("warn", "profile %s reload after refresh failed (kept previous config): %s", rec.ID, msg)
			return errors.New(msg)
		}
		s.logf("info", "profile %s refreshed and reloaded", rec.ID)
		return nil
	}

	s.logf("info", "profile %s refreshed", rec.ID)
	return nil
}

func applyUserinfo(rec *store.ProfileRecord, ui Userinfo) {
	if ui.TotalBytes > 0 || ui.UploadBytes > 0 || ui.DownloadBytes > 0 {
		rec.UploadBytes = ui.UploadBytes
		rec.DownloadBytes = ui.DownloadBytes
		rec.TotalBytes = ui.TotalBytes
	}
	if !ui.ExpireAt.IsZero() {
		rec.ExpireAt = ui.ExpireAt
	}
}

func (s *Scheduler) logf(level, format string, args ...any) {
	if s.opts.Logger == nil {
		return
	}
	s.opts.Logger(level, redact.Text(fmt.Sprintf(format, args...)))
}
