package assets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"starline/internal/netguard"
	"starline/internal/redact"
)

const (
	// DefaultMaxAssetBytes caps each downloaded Geo database file at 100 MiB.
	DefaultMaxAssetBytes int64 = 100 * 1024 * 1024
	// DefaultTimeout is the per-request HTTP timeout for asset downloads.
	DefaultTimeout = 60 * time.Second
	// DefaultMirrorTimeout caps a single mirror attempt when multiple mirrors are configured.
	DefaultMirrorTimeout = 20 * time.Second
)

// Asset states reported in AssetStatus.State.
const (
	StateMissing     = "missing"
	StateReady       = "ready"
	StateDownloading = "downloading"
	StateError       = "error"
)

// ErrSyncInProgress is returned when Sync is invoked while another Sync is already running.
var ErrSyncInProgress = errors.New("asset sync already in progress")

// AssetSpec describes a managed Geo data file and its download mirrors.
type AssetSpec struct {
	Name     string   `json:"name"`
	FileName string   `json:"file_name"`
	URLs     []string `json:"urls"`
	SHA256   string   `json:"sha256,omitempty"`    // Optional expected hex SHA-256 digest
	MaxBytes int64    `json:"max_bytes,omitempty"` // Optional per-asset cap; defaults to Options.MaxBytes
}

// AssetStatus reports the local state and last sync status of one asset.
type AssetStatus struct {
	Name      string `json:"name"`
	FileName  string `json:"file_name"`
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	State     string `json:"state"`
	Progress  int    `json:"progress"`
	Error     string `json:"error,omitempty"`
}

// Options configures the assets Manager.
type Options struct {
	CoreDir    string
	Specs      []AssetSpec
	HTTPClient *http.Client // Optional; defaults to netguard.NewSafeHTTPClient
	MaxBytes   int64
	Timeout    time.Duration
	OnUpdated  func(name string) // Optional; invoked outside locks when an asset file is freshly downloaded/replaced
}

// DefaultSpecs returns the standard Mihomo Geo database assets with primary and mirror URLs.
func DefaultSpecs() []AssetSpec {
	return []AssetSpec{
		{
			Name:     "geoip",
			FileName: "geoip.metadb",
			URLs: []string{
				"https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geoip.metadb",
				"https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geoip.metadb",
				"https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geoip.metadb",
			},
			MaxBytes: DefaultMaxAssetBytes,
		},
		{
			Name:     "geosite",
			FileName: "geosite.dat",
			URLs: []string{
				"https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geosite.dat",
				"https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geosite.dat",
				"https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/geosite.dat",
			},
			MaxBytes: DefaultMaxAssetBytes,
		},
		{
			Name:     "asn",
			FileName: "GeoLite2-ASN.mmdb",
			URLs: []string{
				"https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/GeoLite2-ASN.mmdb",
				"https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/GeoLite2-ASN.mmdb",
				"https://cdn.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@release/GeoLite2-ASN.mmdb",
			},
			MaxBytes: DefaultMaxAssetBytes,
		},
	}
}

type assetValidator struct {
	etag         string
	lastModified string
}

type downloadResult struct {
	sha256       string
	size         int64
	notModified  bool
	etag         string
	lastModified string
}

// Manager manages Geo data assets stored in <DataDir>/core/.
type Manager struct {
	coreDir       string
	specs         []AssetSpec
	client        *http.Client
	maxBytes      int64
	timeout       time.Duration
	mirrorTimeout time.Duration
	onUpdated     func(name string)

	syncMu     sync.Mutex
	mu         sync.RWMutex
	states     map[string]AssetStatus
	validators map[string]assetValidator
}

// NewManager creates an assets Manager backed by netguard.NewSafeHTTPClient by default.
func NewManager(opts Options) *Manager {
	specs := opts.Specs
	if len(specs) == 0 {
		specs = DefaultSpecs()
	} else {
		copied := make([]AssetSpec, len(specs))
		for i, sp := range specs {
			sp.URLs = append([]string(nil), sp.URLs...)
			copied[i] = sp
		}
		specs = copied
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxAssetBytes
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	client := opts.HTTPClient
	if client == nil {
		client = netguard.NewSafeHTTPClient(netguard.Options{Timeout: timeout})
	}
	return &Manager{
		coreDir:       opts.CoreDir,
		specs:         specs,
		client:        client,
		maxBytes:      maxBytes,
		timeout:       timeout,
		mirrorTimeout: DefaultMirrorTimeout,
		onUpdated:     opts.OnUpdated,
		states:        make(map[string]AssetStatus, len(specs)),
		validators:    make(map[string]assetValidator, len(specs)),
	}
}

// CoreDir returns the directory where assets are stored.
func (m *Manager) CoreDir() string {
	return m.coreDir
}

// Status returns the current status snapshot for every managed asset.
func (m *Manager) Status() []AssetStatus {
	type snapshot struct {
		spec  AssetSpec
		state AssetStatus
		path  string
	}
	snaps := make([]snapshot, 0, len(m.specs))

	m.mu.RLock()
	for _, sp := range m.specs {
		snaps = append(snaps, snapshot{
			spec:  sp,
			state: m.states[sp.FileName],
			path:  filepath.Join(m.coreDir, sp.FileName),
		})
	}
	m.mu.RUnlock()

	out := make([]AssetStatus, 0, len(snaps))
	for _, sn := range snaps {
		st := sn.state
		st.Name = sn.spec.Name
		st.FileName = sn.spec.FileName
		st.Path = sn.path

		if fi, err := os.Stat(sn.path); err == nil && !fi.IsDir() {
			st.Exists = true
			st.SizeBytes = fi.Size()
			st.UpdatedAt = fi.ModTime().UTC().Format(time.RFC3339)
			if st.State == "" || st.State == StateMissing {
				st.State = StateReady
				st.Progress = 100
			}
		} else {
			st.Exists = false
			st.SizeBytes = 0
			st.UpdatedAt = ""
			if st.State == "" || st.State == StateReady {
				st.State = StateMissing
				st.Progress = 0
			}
		}
		out = append(out, st)
	}
	return out
}

// Sync downloads all managed assets sequentially with primary+mirror fallback,
// optional SHA-256 verification, strict size limits, and atomic rename.
func (m *Manager) Sync(ctx context.Context, onProgress func(AssetStatus)) error {
	if !m.syncMu.TryLock() {
		return ErrSyncInProgress
	}
	defer m.syncMu.Unlock()

	if m.coreDir == "" {
		return errors.New("asset core directory is not configured")
	}
	if err := os.MkdirAll(m.coreDir, 0o700); err != nil {
		return fmt.Errorf("create core dir: %w", err)
	}
	pruneStaleTempFiles(m.coreDir, time.Now().Add(-1*time.Hour))

	var errs []string
	for _, sp := range m.specs {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err().Error())
			break
		}
		if err := m.syncOne(ctx, sp, onProgress); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %s", sp.FileName, redact.Text(err.Error())))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func validatorKey(fileName, rawURL string) string {
	return fileName + "\x00" + rawURL
}

func (m *Manager) syncOne(ctx context.Context, sp AssetSpec, onProgress func(AssetStatus)) error {
	target := filepath.Join(m.coreDir, sp.FileName)
	maxBytes := sp.MaxBytes
	if maxBytes <= 0 {
		maxBytes = m.maxBytes
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(sp.SHA256))

	m.mu.RLock()
	prevSHA := m.states[sp.FileName].SHA256
	m.mu.RUnlock()

	if len(sp.URLs) == 0 {
		err := errors.New("no download URLs configured")
		errSHA := ""
		if assetFileExists(target) {
			errSHA = prevSHA
		}
		m.updateState(sp, target, StateError, 0, errSHA, err.Error(), onProgress)
		return err
	}

	m.updateState(sp, target, StateDownloading, 0, prevSHA, "", onProgress)

	attemptTimeout := m.mirrorAttemptTimeout(len(sp.URLs))

	var lastErr error
	for _, rawURL := range sp.URLs {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}
		vKey := validatorKey(sp.FileName, rawURL)
		m.mu.RLock()
		val := m.validators[vKey]
		m.mu.RUnlock()

		attemptCtx := ctx
		var cancel context.CancelFunc
		if attemptTimeout > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, attemptTimeout)
		}
		res, err := m.downloadAndVerify(attemptCtx, rawURL, target, expectedSHA, maxBytes, val, func(pct int) {
			m.updateState(sp, target, StateDownloading, pct, prevSHA, "", onProgress)
		})
		if cancel != nil {
			cancel()
		}
		if err == nil {
			if res.notModified {
				m.mu.Lock()
				cur := m.validators[vKey]
				if res.etag != "" {
					cur.etag = res.etag
				}
				if res.lastModified != "" {
					cur.lastModified = res.lastModified
				}
				if cur.etag != "" || cur.lastModified != "" {
					m.validators[vKey] = cur
				}
				m.mu.Unlock()
				m.updateState(sp, target, StateReady, 100, prevSHA, "", onProgress)
				return nil
			}
			m.mu.Lock()
			if res.etag != "" || res.lastModified != "" {
				m.validators[vKey] = assetValidator{
					etag:         res.etag,
					lastModified: res.lastModified,
				}
			} else {
				delete(m.validators, vKey)
			}
			m.mu.Unlock()
			m.updateState(sp, target, StateReady, 100, res.sha256, "", onProgress)
			if m.onUpdated != nil {
				m.onUpdated(sp.Name)
			}
			_ = res.size
			return nil
		}
		lastErr = err
	}

	msg := "download failed"
	if lastErr != nil {
		msg = redact.SanitizeLogLine(lastErr.Error())
	}
	errSHA := ""
	if assetFileExists(target) {
		errSHA = prevSHA
	}
	m.updateState(sp, target, StateError, 0, errSHA, msg, onProgress)
	return errors.New(msg)
}

func (m *Manager) mirrorAttemptTimeout(urlCount int) time.Duration {
	if urlCount <= 1 {
		return 0
	}
	limit := m.mirrorTimeout
	if limit <= 0 {
		limit = DefaultMirrorTimeout
	}
	if m.timeout > 0 && m.timeout < limit {
		limit = m.timeout
	}
	return limit
}

func (m *Manager) downloadAndVerify(
	ctx context.Context,
	rawURL, target, expectedSHA string,
	maxBytes int64,
	val assetValidator,
	onPct func(int),
) (downloadResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return downloadResult{}, err
	}
	exists := assetFileExists(target)
	if exists {
		if val.etag != "" {
			req.Header.Set("If-None-Match", val.etag)
		}
		if val.lastModified != "" {
			req.Header.Set("If-Modified-Since", val.lastModified)
		}
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return downloadResult{}, err
	}
	defer resp.Body.Close()

	respETag := strings.TrimSpace(resp.Header.Get("ETag"))
	respLastMod := strings.TrimSpace(resp.Header.Get("Last-Modified"))

	if resp.StatusCode == http.StatusNotModified && exists {
		return downloadResult{
			notModified:  true,
			etag:         respETag,
			lastModified: respLastMod,
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return downloadResult{}, fmt.Errorf("HTTP %d from mirror", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return downloadResult{}, fmt.Errorf("asset exceeds size limit (%d > %d bytes)", resp.ContentLength, maxBytes)
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".asset-*.tmp")
	if err != nil {
		return downloadResult{}, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxBytes+1)
	var written int64
	lastPct := -1
	buf := make([]byte, 32*1024)

	for {
		n, readErr := limited.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxBytes {
				_ = tmp.Close()
				return downloadResult{}, fmt.Errorf("asset exceeds size limit of %d bytes", maxBytes)
			}
			if _, wErr := tmp.Write(buf[:n]); wErr != nil {
				_ = tmp.Close()
				return downloadResult{}, wErr
			}
			_, _ = hasher.Write(buf[:n])
			if onPct != nil && resp.ContentLength > 0 {
				pct := int(written * 100 / resp.ContentLength)
				if pct > 99 {
					pct = 99
				}
				if pct != lastPct {
					lastPct = pct
					onPct(pct)
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			return downloadResult{}, readErr
		}
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return downloadResult{}, fmt.Errorf("sync temp asset: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return downloadResult{}, err
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if expectedSHA != "" && actualSHA != expectedSHA {
		return downloadResult{}, fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expectedSHA, actualSHA)
	}

	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = err
	}
	if err := renameWithRetry(tmpPath, target); err != nil {
		return downloadResult{}, fmt.Errorf("atomic rename: %w", err)
	}
	cleanup = false
	return downloadResult{
		sha256:       actualSHA,
		size:         written,
		etag:         respETag,
		lastModified: respLastMod,
	}, nil
}

var renameBackoffs = []time.Duration{
	15 * time.Millisecond,
	30 * time.Millisecond,
	60 * time.Millisecond,
	95 * time.Millisecond,
}

func renameWithRetry(oldPath, newPath string) error {
	return renameWithRetryImpl(os.Rename, time.Sleep, isTransientRenameErr, oldPath, newPath)
}

func renameWithRetryImpl(
	renameFn func(string, string) error,
	sleepFn func(time.Duration),
	retryable func(error) bool,
	oldPath, newPath string,
) error {
	var err error
	for attempt := 0; attempt <= len(renameBackoffs); attempt++ {
		err = renameFn(oldPath, newPath)
		if err == nil || attempt == len(renameBackoffs) || !retryable(err) {
			return err
		}
		sleepFn(renameBackoffs[attempt])
	}
	return err
}

func pruneStaleTempFiles(dir string, cutoff time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, ".asset-") || !strings.HasSuffix(name, ".tmp") {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func assetFileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func (m *Manager) updateState(sp AssetSpec, path, state string, progress int, sha, errMsg string, onProgress func(AssetStatus)) {
	st := AssetStatus{
		Name:     sp.Name,
		FileName: sp.FileName,
		Path:     path,
		State:    state,
		Progress: progress,
		SHA256:   sha,
		Error:    errMsg,
	}
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		st.Exists = true
		st.SizeBytes = fi.Size()
		st.UpdatedAt = fi.ModTime().UTC().Format(time.RFC3339)
	}
	m.mu.Lock()
	m.states[sp.FileName] = st
	m.mu.Unlock()
	if onProgress != nil {
		onProgress(st)
	}
}
