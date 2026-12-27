package profile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"starline/internal/redact"
	"starline/internal/store"
)

const (
	// DefaultSchedulerCheckInterval is the default polling interval for background subscription refreshes.
	DefaultSchedulerCheckInterval = 5 * time.Minute
	// DefaultStartupCatchupDelay is the delay after Start before the initial catchup check runs.
	DefaultStartupCatchupDelay = 20 * time.Second
)

var refreshBackoffSteps = []time.Duration{
	5 * time.Minute,
	10 * time.Minute,
	20 * time.Minute,
	time.Hour,
}

// ProfileStore is the narrow persistence contract required by Scheduler.
// *store.Store satisfies this interface directly.
type ProfileStore interface {
	ListProfiles(ctx context.Context) ([]store.ProfileRecord, error)
	UpsertProfile(ctx context.Context, p store.ProfileRecord) error
}

// ProfileGetter is an optional extension of ProfileStore allowing refreshOne to
// re-read the latest profile row before applying or persisting updates so
// concurrent deletes, renames, URL edits, or active-profile switches are not clobbered.
// *store.Store satisfies this interface directly.
type ProfileGetter interface {
	GetProfile(ctx context.Context, id string) (store.ProfileRecord, error)
}

// SubscriptionFetcher is the narrow HTTP fetch contract required by Scheduler.
// *Fetcher satisfies this interface directly.
type SubscriptionFetcher interface {
	Fetch(ctx context.Context, rawURL, etag, userAgent string) (FetchResult, error)
}

// ConditionalFetcher is an optional extension of SubscriptionFetcher that
// sends both If-None-Match (ETag) and If-Modified-Since (Last-Modified).
// *Fetcher satisfies this interface directly.
type ConditionalFetcher interface {
	FetchConditional(ctx context.Context, rawURL, etag, lastModified, userAgent string) (FetchResult, error)
}

// SchedulerOptions configures automatic background subscription refresh.
type SchedulerOptions struct {
	Store     ProfileStore
	Fetcher   SubscriptionFetcher
	DecryptFn func([]byte) ([]byte, error)
	EncryptFn func([]byte) ([]byte, error)
	// ApplyLocker serializes post-download reads, compilation and writes with
	// profile edits and activation. Apply callbacks must not acquire it again.
	ApplyLocker sync.Locker
	// ValidateAndApplyActiveWithCommit, when set (preferred), compiles, preflights,
	// and reloads the active profile while running commit inside the apply coordinator's
	// Commit hook so DB persistence failures trigger automatic kernel rollback.
	ValidateAndApplyActiveWithCommit func(ctx context.Context, profileID string, yamlBody []byte, commit func(context.Context) error) error
	// ValidateAndApplyActive, when set, is called with the fetched YAML body
	// BEFORE the new ContentYAMLEnc is persisted to the store for the active
	// profile, eliminating the crash window between DB write and kernel reload.
	ValidateAndApplyActive func(ctx context.Context, profileID string, yamlBody []byte) error
	// OnActiveUpdated is called after persisting the active profile when
	// ValidateAndApplyActive is not set. On failure, the previous YAML, ETag,
	// userinfo, and LastUpdatedAt are restored cleanly.
	OnActiveUpdated func(ctx context.Context, profileID string) error
	CheckInterval   time.Duration
	// StartupDelay controls the initial catchup check delay after Start().
	// 0 defaults to DefaultStartupCatchupDelay (20s); negative disables it.
	StartupDelay time.Duration
	Enabled      *bool // Optional initial enabled state; defaults to true when nil.
	NowFn        func() time.Time
	Logger       func(level, msg string)
}

type subscriptionValidator struct {
	urlEnc, userAgent, value string
	updatedAt                time.Time
}

type profileBackoff struct {
	failures    int
	nextRetryAt time.Time
}

type profileLockEntry struct {
	mu   sync.Mutex
	refs int
}

// Scheduler periodically refreshes due remote subscriptions using ETag conditional GETs.
// When the active profile receives new content, ValidateAndApplyActive (preferred) or
// OnActiveUpdated is called to compile, preflight, and atomically reload the kernel;
// failures preserve the previous working configuration and record a redacted last_error
// with exponential backoff.
type Scheduler struct {
	opts            SchedulerOptions
	backoffJitterFn func(time.Duration) time.Duration

	mu           sync.Mutex
	enabled      bool
	running      bool
	cancel       context.CancelFunc
	doneCh       chan struct{}
	backoff      map[string]profileBackoff
	lastModified map[string]subscriptionValidator

	profileLocksMu sync.Mutex
	profileLocks   map[string]*profileLockEntry

	runMu sync.Mutex
}

// NewScheduler creates a background subscription refresh Scheduler.
func NewScheduler(opts SchedulerOptions) *Scheduler {
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = DefaultSchedulerCheckInterval
	}
	if opts.StartupDelay == 0 {
		opts.StartupDelay = DefaultStartupCatchupDelay
	}
	if opts.NowFn == nil {
		opts.NowFn = func() time.Time { return time.Now().UTC() }
	}
	enabled := true
	if opts.Enabled != nil {
		enabled = *opts.Enabled
	}
	return &Scheduler{
		opts:            opts,
		backoffJitterFn: jitterBackoffTenPercent,
		enabled:         enabled,
		backoff:         make(map[string]profileBackoff),
		lastModified:    make(map[string]subscriptionValidator),
		profileLocks:    make(map[string]*profileLockEntry),
	}
}

func jitterBackoffTenPercent(base time.Duration) time.Duration {
	if base <= 0 {
		return 0
	}
	factor := 0.9 + rand.Float64()*0.2
	return time.Duration(float64(base) * factor)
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

// LockProfile acquires a per-profile mutex to serialize refreshes targeting the
// same profile ID. Call the returned function to release the lock.
func (s *Scheduler) LockProfile(id string) func() {
	entry := s.retainProfileLock(id)
	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			s.releaseProfileLock(id, entry)
		})
	}
}

// TryLockProfile attempts to acquire the per-profile mutex without blocking.
// If acquired, it returns (unlock, true); otherwise (nil, false).
func (s *Scheduler) TryLockProfile(id string) (func(), bool) {
	entry := s.retainProfileLock(id)
	if !entry.mu.TryLock() {
		s.releaseProfileLock(id, entry)
		return nil, false
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			s.releaseProfileLock(id, entry)
		})
	}, true
}

func (s *Scheduler) retainProfileLock(id string) *profileLockEntry {
	s.profileLocksMu.Lock()
	entry, ok := s.profileLocks[id]
	if !ok {
		entry = &profileLockEntry{}
		s.profileLocks[id] = entry
	}
	entry.refs++
	s.profileLocksMu.Unlock()
	return entry
}

func (s *Scheduler) releaseProfileLock(id string, entry *profileLockEntry) {
	s.profileLocksMu.Lock()
	entry.refs--
	if entry.refs <= 0 && s.profileLocks[id] == entry {
		delete(s.profileLocks, id)
	}
	s.profileLocksMu.Unlock()
}

func (s *Scheduler) inBackoff(id string, now time.Time) bool {
	s.mu.Lock()
	b, ok := s.backoff[id]
	s.mu.Unlock()
	return ok && now.Before(b.nextRetryAt)
}

func (s *Scheduler) recordBackoff(id string, now time.Time) {
	s.mu.Lock()
	b := s.backoff[id]
	b.failures++
	idx := b.failures - 1
	if idx >= len(refreshBackoffSteps) {
		idx = len(refreshBackoffSteps) - 1
	}
	delay := refreshBackoffSteps[idx]
	if s.backoffJitterFn != nil {
		delay = s.backoffJitterFn(delay)
	}
	b.nextRetryAt = now.Add(delay)
	s.backoff[id] = b
	s.mu.Unlock()
}

func (s *Scheduler) clearBackoff(id string) {
	s.mu.Lock()
	delete(s.backoff, id)
	s.mu.Unlock()
}

func (s *Scheduler) pruneBackoff(activeIDs map[string]struct{}) {
	s.mu.Lock()
	for id := range s.backoff {
		if _, ok := activeIDs[id]; !ok {
			delete(s.backoff, id)
		}
	}
	for id := range s.lastModified {
		if _, ok := activeIDs[id]; !ok {
			delete(s.lastModified, id)
		}
	}
	s.mu.Unlock()
}

func (s *Scheduler) getLastModified(rec store.ProfileRecord) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.lastModified[rec.ID]
	if v.urlEnc != string(rec.URLEnc) || v.userAgent != rec.UserAgent || !v.updatedAt.Equal(rec.UpdatedAt) {
		return ""
	}
	return v.value
}

func (s *Scheduler) setLastModified(rec store.ProfileRecord, lm string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if lm == "" {
		delete(s.lastModified, rec.ID)
	} else {
		s.lastModified[rec.ID] = subscriptionValidator{
			urlEnc: string(rec.URLEnc), userAgent: rec.UserAgent, updatedAt: rec.UpdatedAt, value: lm,
		}
	}
}

// Start launches the background polling loop (idempotent until Stop).
// A cancellable child context is derived so Stop() immediately cancels any
// in-flight subscription fetch.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	s.running = true
	s.cancel = cancel
	s.doneCh = doneCh
	interval := s.opts.CheckInterval
	startupDelay := s.opts.StartupDelay
	s.mu.Unlock()

	go s.loop(runCtx, cancel, interval, startupDelay, doneCh)
}

// Stop immediately cancels any in-flight refresh and waits for the polling loop to exit.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	cancel := s.cancel
	doneCh := s.doneCh
	s.running = false
	s.cancel = nil
	s.doneCh = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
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

func (s *Scheduler) loop(ctx context.Context, cancel context.CancelFunc, interval, startupDelay time.Duration, doneCh chan struct{}) {
	defer close(doneCh)
	defer cancel()

	var startupTimer *time.Timer
	var startupCh <-chan time.Time
	if startupDelay >= 0 {
		startupTimer = time.NewTimer(startupDelay)
		startupCh = startupTimer.C
		defer startupTimer.Stop()
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	runCheck := func() {
		if !s.Enabled() {
			return
		}
		if !s.runMu.TryLock() {
			return
		}
		_ = s.runOnceLocked(ctx)
		s.runMu.Unlock()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-startupCh:
			startupCh = nil
			runCheck()
		case <-ticker.C:
			runCheck()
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
		if ctx.Err() == nil {
			s.logf("warn", "list profiles for scheduled refresh failed: %s", redact.Text(err.Error()))
		}
		return err
	}

	activeIDs := make(map[string]struct{}, len(profiles))
	for _, rec := range profiles {
		activeIDs[rec.ID] = struct{}{}
	}
	s.pruneBackoff(activeIDs)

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
		if s.inBackoff(rec.ID, now) {
			continue
		}
		unlock, ok := s.TryLockProfile(rec.ID)
		if !ok {
			continue
		}
		if err := s.refreshOne(ctx, rec, now); err != nil {
			recordErr(err)
		}
		unlock()
	}
	return firstErr
}

func (s *Scheduler) loadLatestProfile(ctx context.Context, fallback store.ProfileRecord) (store.ProfileRecord, bool, error) {
	pg, ok := s.opts.Store.(ProfileGetter)
	if !ok {
		return fallback, true, nil
	}
	latest, err := pg.GetProfile(ctx, fallback.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ProfileRecord{}, false, nil
	}
	if err != nil {
		return store.ProfileRecord{}, false, err
	}
	return latest, true, nil
}

func (s *Scheduler) upsertProfileLogged(ctx context.Context, rec store.ProfileRecord, reason string) error {
	if err := s.opts.Store.UpsertProfile(ctx, rec); err != nil {
		s.logf("warn", "profile %s %s save failed: %s", rec.ID, reason, redact.Text(err.Error()))
		return err
	}
	return nil
}

func (s *Scheduler) recordRefreshFailure(ctx context.Context, snapshot store.ProfileRecord, now time.Time, msg string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	latest, exists, err := s.loadLatestProfile(ctx, snapshot)
	if err != nil {
		return err
	}
	if !exists || !latest.SameSubscriptionSource(snapshot) || latest.UpdateIntervalMin <= 0 || !s.Enabled() {
		return nil
	}
	snapshot = latest
	snapshot.LastError = msg
	_ = s.upsertProfileLogged(ctx, snapshot, "failure metadata")
	s.recordBackoff(snapshot.ID, now)
	s.logf("warn", "profile %s refresh failed: %s", snapshot.ID, msg)
	return errors.New(msg)
}

func (s *Scheduler) fetchSubscription(ctx context.Context, rec store.ProfileRecord) (FetchResult, string) {
	rawURL, err := s.opts.DecryptFn(rec.URLEnc)
	if err != nil {
		return FetchResult{}, redact.Text("decrypt subscription URL: " + err.Error())
	}
	// A record can retain metadata after a failed first download. Without
	// cached content a 304 would leave the profile empty for another interval.
	var etag, lastModified string
	if len(rec.ContentYAMLEnc) != 0 {
		etag, lastModified = rec.ETag, s.getLastModified(rec)
	}
	var fres FetchResult
	if cf, ok := s.opts.Fetcher.(ConditionalFetcher); ok {
		fres, err = cf.FetchConditional(ctx, string(rawURL), etag, lastModified, rec.UserAgent)
	} else {
		fres, err = s.opts.Fetcher.Fetch(ctx, string(rawURL), etag, rec.UserAgent)
	}
	if err != nil {
		return FetchResult{}, sanitizeFetchErr(string(rawURL), err)
	}
	return fres, ""
}

func (s *Scheduler) refreshOne(ctx context.Context, rec store.ProfileRecord, now time.Time) error {
	fres, msg := s.fetchSubscription(ctx, rec)
	if s.opts.ApplyLocker != nil {
		s.opts.ApplyLocker.Lock()
		defer s.opts.ApplyLocker.Unlock()
	}
	if !s.Enabled() {
		return nil
	}
	if msg != "" {
		return s.recordRefreshFailure(ctx, rec, now, msg)
	}

	fetchedAt := fres.FetchedAt.UTC()
	if fetchedAt.IsZero() {
		fetchedAt = now
	}

	// Re-read the latest DB state after network I/O so concurrent deletes, renames,
	// URL edits, or active-profile switches are never clobbered by a stale snapshot.
	latest, exists, gerr := s.loadLatestProfile(ctx, rec)
	if gerr != nil {
		return gerr
	}
	if !exists {
		s.logf("info", "profile %s deleted during refresh; discarding fetched result", rec.ID)
		return nil
	}
	if !latest.SameSubscriptionSource(rec) {
		s.logf("info", "profile %s source changed during refresh; discarding stale result", rec.ID)
		return nil
	}
	if latest.UpdateIntervalMin <= 0 {
		// The profile was switched to manual updates while the request ran.
		return nil
	}
	prev := latest
	rec = latest

	applyUserinfo(&rec, fres.Userinfo)

	if fres.Unchanged(rec.ContentYAMLEnc, s.opts.DecryptFn) {
		if !fres.NotModified || fres.ETag != "" {
			rec.ETag = fres.ETag
		}
		rec.LastUpdatedAt = fetchedAt
		rec.LastError = ""
		if err := s.upsertProfileLogged(ctx, rec, "unchanged metadata"); err != nil {
			return err
		}
		if !fres.NotModified || fres.LastModified != "" {
			s.setLastModified(rec, fres.LastModified)
		}
		s.clearBackoff(rec.ID)
		s.logf("info", "profile %s unchanged; skipped reload", rec.ID)
		return nil
	}

	if len(fres.Body) == 0 {
		msg := "fetched subscription body is empty; keeping previous config"
		return s.recordRefreshFailure(ctx, prev, now, msg)
	}

	encBody, err := s.opts.EncryptFn(fres.Body)
	if err != nil {
		msg := redact.Text("encrypt fetched profile YAML: " + err.Error())
		return s.recordRefreshFailure(ctx, prev, now, msg)
	}

	// Preferred crash-safe path: validate, compile, reload, and commit inside
	// the apply coordinator's Commit hook so DB write failures roll back the kernel.
	if rec.Active && s.opts.ValidateAndApplyActiveWithCommit != nil {
		committed := false
		actErr := s.opts.ValidateAndApplyActiveWithCommit(ctx, rec.ID, fres.Body, func(cctx context.Context) error {
			saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(cctx), 5*time.Second)
			defer saveCancel()
			cur, curExists, cerr := s.loadLatestProfile(saveCtx, rec)
			if cerr != nil {
				return cerr
			}
			if !curExists {
				return errors.New("profile deleted during active reload")
			}
			if !cur.Active || !cur.SameSubscriptionSource(prev) {
				return errors.New("profile deactivated or source changed during active reload")
			}
			applyUserinfo(&cur, fres.Userinfo)
			cur.SetRefreshedContent(encBody, fetchedAt)
			cur.ETag = fres.ETag
			cur.LastError = ""
			if err := s.upsertProfileLogged(saveCtx, cur, "post-reload"); err != nil {
				return err
			}
			rec = cur
			committed = true
			return nil
		})
		if actErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			msg := redact.Text(actErr.Error())
			if !committed {
				return s.recordRefreshFailure(ctx, prev, now, msg)
			}
			s.logf("warn", "profile %s reload after refresh failed (kept previous config): %s", rec.ID, msg)
			return errors.New(msg)
		}
		s.setLastModified(rec, fres.LastModified)
		s.clearBackoff(rec.ID)
		s.logf("info", "profile %s refreshed and reloaded", rec.ID)
		return nil
	}

	if rec.Active && s.opts.ValidateAndApplyActive != nil {
		if actErr := s.opts.ValidateAndApplyActive(ctx, rec.ID, fres.Body); actErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			msg := redact.Text(actErr.Error())
			return s.recordRefreshFailure(ctx, prev, now, msg)
		}
		// Detach the post-apply DB commit briefly so shutdown cancellation cannot split-brain kernel vs DB.
		saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer saveCancel()
		cur, exists, err := s.loadLatestProfile(saveCtx, rec)
		if err != nil {
			return err
		}
		if !exists || !cur.Active || !cur.SameSubscriptionSource(prev) {
			return nil
		}
		rec = cur
		applyUserinfo(&rec, fres.Userinfo)
		rec.SetRefreshedContent(encBody, fetchedAt)
		rec.ETag = fres.ETag
		rec.LastError = ""
		if err := s.upsertProfileLogged(saveCtx, rec, "post-reload"); err != nil {
			return err
		}
		s.setLastModified(rec, fres.LastModified)
		s.clearBackoff(rec.ID)
		s.logf("info", "profile %s refreshed and reloaded", rec.ID)
		return nil
	}

	rec.SetRefreshedContent(encBody, fetchedAt)
	rec.ETag = fres.ETag
	rec.LastError = ""
	if err := s.upsertProfileLogged(ctx, rec, "refreshed"); err != nil {
		return err
	}

	if rec.Active && s.opts.OnActiveUpdated != nil {
		if actErr := s.opts.OnActiveUpdated(ctx, rec.ID); actErr != nil {
			msg := redact.Text(actErr.Error())
			// Restore previous stored YAML, ETag, userinfo, and LastUpdatedAt
			// (use a detached short timeout so cancellation never strands bad YAML).
			restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if ctx.Err() == nil {
				prev.LastError = msg
				s.recordBackoff(prev.ID, now)
			}
			_ = s.upsertProfileLogged(restoreCtx, prev, "rollback")
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.logf("warn", "profile %s reload after refresh failed (kept previous config): %s", rec.ID, msg)
			return errors.New(msg)
		}
		s.setLastModified(rec, fres.LastModified)
		s.clearBackoff(rec.ID)
		s.logf("info", "profile %s refreshed and reloaded", rec.ID)
		return nil
	}

	s.setLastModified(rec, fres.LastModified)
	s.clearBackoff(rec.ID)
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
