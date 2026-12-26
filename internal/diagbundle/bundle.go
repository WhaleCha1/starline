package diagbundle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"starline/internal/redact"
)

const (
	// Entry names allowed in a diagnostic bundle archive.
	EntryManifest        = "manifest.json"
	EntryHealth          = "health.json"
	EntryDetection       = "detection.json"
	EntryProfilesSummary = "profiles_summary.json"
	EntryHistogram       = "histogram.json"
	EntryReliability     = "reliability.json"
	EntryAssets          = "assets.json"
	LogsDirPrefix        = "logs/"

	defaultMaxLogFileBytes int64 = 2 << 20 // 2 MiB per log file
	maxLogFiles                  = 20
)

var allowedJSONEntries = map[string]struct{}{
	EntryManifest:        {},
	EntryHealth:          {},
	EntryDetection:       {},
	EntryProfilesSummary: {},
	EntryHistogram:       {},
	EntryReliability:     {},
	EntryAssets:          {},
}

var sensitiveJSONKeys = map[string]struct{}{
	"url":              {},
	"url_enc":          {},
	"subscription_url": {},
	"sub_url":          {},
	"token":            {},
	"auth_token":       {},
	"access_token":     {},
	"refresh_token":    {},
	"csrf":             {},
	"csrf_token":       {},
	"secret":           {},
	"client_secret":    {},
	"password":         {},
	"passwd":           {},
	"api_key":          {},
	"apikey":           {},
	"private_key":      {},
	"uuid":             {},
	"cookie":           {},
	"set-cookie":       {},
	"authorization":    {},
	"content":          {},
	"content_yaml":     {},
	"content_yaml_enc": {},
	"raw_yaml":         {},
	"yaml":             {},
	"ciphertext":       {},
	"dpapi":            {},
	"starline_sid":     {},
	"x-starline-csrf":  {},
}

// Manifest contains non-sensitive bundle metadata.
type Manifest struct {
	Version     string   `json:"version"`
	GeneratedAt string   `json:"generated_at"`
	OS          string   `json:"os"`
	Arch        string   `json:"arch"`
	GoVersion   string   `json:"go_version,omitempty"`
	SkippedLogs []string `json:"skipped_logs,omitempty"`
}

// ProfileSummary contains strictly non-sensitive subscription metadata.
// URLs, tokens, ETags, credentials, and raw YAML contents are intentionally excluded.
type ProfileSummary struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Active        bool     `json:"active"`
	HasURL        bool     `json:"has_url"`
	Status        string   `json:"status"`
	LastUpdatedAt string   `json:"last_updated_at,omitempty"`
	LastError     string   `json:"last_error,omitempty"`
	UploadBytes   int64    `json:"upload_bytes"`
	DownloadBytes int64    `json:"download_bytes"`
	TotalBytes    int64    `json:"total_bytes"`
	ExpireAt      string   `json:"expire_at,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

// Input defines the whitelisted data written into a diagnostic .zip bundle.
// Arbitrary extra files, raw YAML configs, DPAPI blobs, and tokens are never accepted.
type Input struct {
	Version         string
	GeneratedAt     time.Time
	Health          any
	Detection       any
	ProfilesSummary []ProfileSummary
	Histogram       any
	Reliability     any
	Assets          any
	// LogDir optionally specifies a directory from which flat *.jsonl files are
	// read (symlinks and subdirectories skipped) and redacted via redact.Text.
	LogDir string
	// LogFiles optionally supplies named *.jsonl payloads (base filename only).
	LogFiles map[string][]byte
	// MaxLogFileBytes limits bytes read from each log file (defaults to 2 MiB).
	MaxLogFileBytes int64
}

// IsAllowedEntry reports whether name strictly matches the diagnostic bundle whitelist.
func IsAllowedEntry(name string) bool {
	if _, ok := allowedJSONEntries[name]; ok {
		return true
	}
	if !strings.HasPrefix(name, LogsDirPrefix) {
		return false
	}
	base := strings.TrimPrefix(name, LogsDirPrefix)
	if base == "" || base == ".jsonl" {
		return false
	}
	if strings.ContainsAny(base, `/\`) || strings.Contains(base, "..") {
		return false
	}
	return strings.HasSuffix(strings.ToLower(base), ".jsonl")
}

// Build returns the complete redacted diagnostic bundle as zip bytes.
func Build(in Input) ([]byte, error) {
	var buf bytes.Buffer
	if err := Write(&buf, in); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Write streams a whitelist-only, redacted diagnostic .zip archive to w.
func Write(w io.Writer, in Input) error {
	if w == nil {
		return errors.New("diagnostic bundle writer is nil")
	}

	genAt := in.GeneratedAt.UTC()
	if genAt.IsZero() {
		genAt = time.Now().UTC()
	}
	version := strings.TrimSpace(in.Version)
	if version == "" {
		version = "unknown"
	}

	maxBytes := in.MaxLogFileBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxLogFileBytes
	}

	logs, skippedLogs, err := collectLogs(in.LogDir, in.LogFiles, maxBytes)
	if err != nil {
		return err
	}

	zw := zip.NewWriter(w)

	manifest := Manifest{
		Version:     redact.Text(version),
		GeneratedAt: genAt.Format(time.RFC3339),
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		GoVersion:   runtime.Version(),
		SkippedLogs: skippedLogs,
	}
	if err := writeJSONEntry(zw, EntryManifest, manifest, genAt, false); err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeJSONEntry(zw, EntryHealth, defaultObject(in.Health), genAt, true); err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeJSONEntry(zw, EntryDetection, defaultObject(in.Detection), genAt, true); err != nil {
		_ = zw.Close()
		return err
	}

	profiles := sanitizeProfiles(in.ProfilesSummary)
	if err := writeJSONEntry(zw, EntryProfilesSummary, profiles, genAt, false); err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeJSONEntry(zw, EntryHistogram, defaultObject(in.Histogram), genAt, true); err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeJSONEntry(zw, EntryReliability, defaultObject(in.Reliability), genAt, true); err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeJSONEntry(zw, EntryAssets, defaultObject(in.Assets), genAt, true); err != nil {
		_ = zw.Close()
		return err
	}

	names := make([]string, 0, len(logs))
	for name := range logs {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > maxLogFiles {
		names = names[len(names)-maxLogFiles:]
	}

	for _, entryName := range names {
		redacted := redactJSONL(logs[entryName])
		if err := writeEntry(zw, entryName, redacted, genAt); err != nil {
			_ = zw.Close()
			return err
		}
	}

	return zw.Close()
}

func defaultObject(v any) any {
	if v == nil {
		return map[string]any{}
	}
	return v
}

func sanitizeProfiles(in []ProfileSummary) []ProfileSummary {
	out := make([]ProfileSummary, 0, len(in))
	for _, p := range in {
		warnings := make([]string, 0, len(p.Warnings))
		for _, w := range p.Warnings {
			warnings = append(warnings, redact.Text(w))
		}
		out = append(out, ProfileSummary{
			ID:            redact.Text(p.ID),
			Name:          redact.Text(p.Name),
			Kind:          redact.Text(p.Kind),
			Active:        p.Active,
			HasURL:        p.HasURL,
			Status:        redact.Text(p.Status),
			LastUpdatedAt: redact.Text(p.LastUpdatedAt),
			LastError:     redact.Text(p.LastError),
			UploadBytes:   p.UploadBytes,
			DownloadBytes: p.DownloadBytes,
			TotalBytes:    p.TotalBytes,
			ExpireAt:      redact.Text(p.ExpireAt),
			Warnings:      warnings,
		})
	}
	return out
}

func writeJSONEntry(zw *zip.Writer, name string, payload any, modTime time.Time, sanitize bool) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", name, err)
	}
	if sanitize {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var generic any
		if err := dec.Decode(&generic); err != nil {
			return fmt.Errorf("decode %s for sanitization: %w", name, err)
		}
		cleaned := sanitizeJSONValue(generic)
		raw, err = json.MarshalIndent(cleaned, "", "  ")
		if err != nil {
			return fmt.Errorf("re-marshal sanitized %s: %w", name, err)
		}
	} else {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, raw, "", "  "); err != nil {
			return fmt.Errorf("indent %s: %w", name, err)
		}
		raw = pretty.Bytes()
	}
	raw = append(raw, '\n')
	return writeEntry(zw, name, raw, modTime)
}

func sanitizeJSONValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			if _, forbidden := sensitiveJSONKeys[strings.ToLower(strings.TrimSpace(k))]; forbidden {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = sanitizeJSONValue(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = sanitizeJSONValue(item)
		}
		return out
	case string:
		return redact.Text(val)
	default:
		return val
	}
}

func writeEntry(zw *zip.Writer, name string, data []byte, modTime time.Time) error {
	if !IsAllowedEntry(name) {
		return fmt.Errorf("refusing to write non-whitelisted diagnostic entry %q", name)
	}
	hdr := &zip.FileHeader{
		Name:     name,
		Method:   zip.Deflate,
		Modified: modTime,
	}
	hdr.SetMode(0o600)
	f, err := zw.CreateHeader(hdr)
	if err != nil {
		return fmt.Errorf("create zip entry %s: %w", name, err)
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("write zip entry %s: %w", name, err)
	}
	return nil
}

func collectLogs(logDir string, memLogs map[string][]byte, maxBytes int64) (map[string][]byte, []string, error) {
	out := make(map[string][]byte)
	var skipped []string

	if dir := strings.TrimSpace(logDir); dir != "" {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("read log dir: %w", err)
		}
		for _, entry := range entries {
			name := entry.Name()
			zipName := LogsDirPrefix + name
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				if strings.HasSuffix(strings.ToLower(name), ".jsonl") {
					skipped = append(skipped, redact.Text(name+": symlink or directory skipped"))
				}
				continue
			}
			if !IsAllowedEntry(zipName) {
				continue
			}
			data, err := readFileTail(filepath.Join(dir, name), maxBytes)
			if err != nil {
				skipped = append(skipped, redact.Text(name+": "+err.Error()))
				continue
			}
			out[zipName] = data
		}
	}

	for name, data := range memLogs {
		cleanName := strings.TrimPrefix(name, LogsDirPrefix)
		zipName := LogsDirPrefix + cleanName
		if !IsAllowedEntry(zipName) {
			continue
		}
		if int64(len(data)) > maxBytes {
			data = trimTailToLineBoundary(data[int64(len(data))-maxBytes:])
		}
		out[zipName] = data
	}

	sort.Strings(skipped)
	return out, skipped, nil
}

func readFileTail(path string, maxBytes int64) ([]byte, error) {
	f, info, err := openRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	size := info.Size()
	if size <= maxBytes {
		return io.ReadAll(f)
	}
	if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return trimTailToLineBoundary(data), nil
}

func trimTailToLineBoundary(data []byte) []byte {
	if idx := bytes.IndexByte(data, '\n'); idx >= 0 && idx+1 < len(data) {
		return data[idx+1:]
	}
	return data
}

func redactJSONL(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	lines := strings.Split(string(raw), "\n")
	var out strings.Builder
	for i, line := range lines {
		trimmed := strings.TrimSuffix(line, "\r")
		if trimmed == "" {
			if i < len(lines)-1 {
				out.WriteByte('\n')
			}
			continue
		}
		out.WriteString(redactLogLine(trimmed))
		if i < len(lines)-1 {
			out.WriteByte('\n')
		}
	}
	return []byte(out.String())
}

func redactLogLine(line string) string {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var obj any
	if err := dec.Decode(&obj); err == nil {
		// Ensure no trailing garbage after the JSON object before accepting structured redaction.
		var extra any
		if err2 := dec.Decode(&extra); errors.Is(err2, io.EOF) {
			if m, ok := obj.(map[string]any); ok {
				cleaned := sanitizeJSONValue(m)
				if b, mErr := json.Marshal(cleaned); mErr == nil {
					return string(b)
				}
			}
		}
	}
	return redact.Text(line)
}
