package updater

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// ErrInvalidVersion indicates the supplied version string is empty or unsafe.
	ErrInvalidVersion = errors.New("invalid version string")
	// ErrInvalidSignature indicates the manifest Ed25519 signature failed verification.
	ErrInvalidSignature = errors.New("manifest signature verification failed")
	// ErrInvalidManifest indicates the manifest payload failed structural validation.
	ErrInvalidManifest = errors.New("invalid manifest")

	// versionRegexp permits clean semver-like strings only (no paths, URLs, whitespace, or shell chars).
	versionRegexp = regexp.MustCompile(`^[vV]?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z][0-9A-Za-z.-]*)?$`)
)

// ManifestAsset describes a single OS/Arch kernel binary published in a signed manifest.
type ManifestAsset struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	FileName  string `json:"file_name"`
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// Manifest is the self-signed update manifest payload.
// Starline signs its own manifest with Ed25519 rather than assuming upstream kernel binaries carry signatures.
type Manifest struct {
	Version     string          `json:"version"`
	PublishedAt string          `json:"published_at"`
	Assets      []ManifestAsset `json:"assets"`
}

// SignedManifest wraps raw manifest JSON bytes alongside a base64-encoded Ed25519 signature.
type SignedManifest struct {
	Manifest  json.RawMessage `json:"manifest"`
	Signature string          `json:"signature"`
}

// ValidateVersion ensures version is a safe semver-like identifier without paths, URLs, or control characters.
func ValidateVersion(version string) error {
	if strings.ContainsAny(version, "\r\n\t\x00") {
		return fmt.Errorf("%w: %q", ErrInvalidVersion, version)
	}
	v := strings.TrimSpace(version)
	if v == "" || len(v) > 64 || strings.Contains(v, "..") || !versionRegexp.MatchString(v) {
		return fmt.Errorf("%w: %q", ErrInvalidVersion, version)
	}
	return nil
}

// ValidateManifest validates required fields, safe asset filenames, SHA-256 hex digests, and URL schemes.
func ValidateManifest(m Manifest) error {
	if err := ValidateVersion(m.Version); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	if len(m.Assets) == 0 {
		return fmt.Errorf("%w: assets list is empty", ErrInvalidManifest)
	}
	for i, a := range m.Assets {
		if strings.TrimSpace(a.OS) == "" || strings.TrimSpace(a.Arch) == "" {
			return fmt.Errorf("%w: asset[%d] missing os/arch", ErrInvalidManifest, i)
		}
		if err := validateAssetFileName(a.FileName); err != nil {
			return fmt.Errorf("%w: asset[%d] file_name: %v", ErrInvalidManifest, i, err)
		}
		if err := validateUpdateURL(a.URL); err != nil {
			return fmt.Errorf("%w: asset[%d] %v", ErrInvalidManifest, i, err)
		}
		digest := strings.TrimSpace(a.SHA256)
		if len(digest) != 64 {
			return fmt.Errorf("%w: asset[%d] sha256 must be 64 hex chars", ErrInvalidManifest, i)
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return fmt.Errorf("%w: asset[%d] invalid sha256 hex", ErrInvalidManifest, i)
		}
		if a.SizeBytes <= 0 {
			return fmt.Errorf("%w: asset[%d] size_bytes must be positive", ErrInvalidManifest, i)
		}
	}
	return nil
}

func validateUpdateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return errors.New("invalid URL or missing host")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return errors.New("plaintext http URL is only allowed for loopback hosts; use https")
	default:
		return errors.New("invalid URL scheme; use https")
	}
}

func validateAssetFileName(name string) error {
	n := strings.TrimSpace(name)
	if n == "" || n == "." || n == ".." {
		return errors.New("empty or dot filename")
	}
	if strings.ContainsAny(n, `/\:*?"<>|`) || strings.Contains(n, "..") {
		return errors.New("contains disallowed path or control characters")
	}
	if filepath.Base(n) != n {
		return errors.New("must be a base filename without directories")
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return errors.New("contains control character")
		}
	}
	return nil
}

// SignManifest validates m, serializes it to canonical JSON bytes, and signs those exact bytes with Ed25519.
// Intended for reuse by the release signing script.
func SignManifest(priv ed25519.PrivateKey, m Manifest) (SignedManifest, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return SignedManifest{}, fmt.Errorf("invalid ed25519 private key size: got %d, want %d", len(priv), ed25519.PrivateKeySize)
	}
	if err := ValidateManifest(m); err != nil {
		return SignedManifest{}, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return SignedManifest{}, fmt.Errorf("marshal manifest: %w", err)
	}
	sig := ed25519.Sign(priv, raw)
	return SignedManifest{
		Manifest:  json.RawMessage(raw),
		Signature: base64.StdEncoding.EncodeToString(sig),
	}, nil
}

// VerifyManifest strictly verifies the Ed25519 signature over sm.Manifest raw bytes
// and validates the decoded Manifest structure. It rejects tampered payloads,
// malformed/non-canonical base64 signatures, unknown fields, and trailing JSON tokens.
func VerifyManifest(pub ed25519.PublicKey, sm SignedManifest) (Manifest, error) {
	if len(pub) != ed25519.PublicKeySize {
		return Manifest{}, fmt.Errorf("invalid ed25519 public key size: got %d, want %d", len(pub), ed25519.PublicKeySize)
	}
	raw := sm.Manifest
	if len(bytes.TrimSpace(raw)) == 0 {
		return Manifest{}, fmt.Errorf("%w: empty manifest payload", ErrInvalidManifest)
	}
	if strings.ContainsAny(sm.Signature, " \t\r\n") {
		return Manifest{}, fmt.Errorf("%w: signature contains whitespace", ErrInvalidSignature)
	}
	if sm.Signature == "" {
		return Manifest{}, fmt.Errorf("%w: missing signature", ErrInvalidSignature)
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(sm.Signature)
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: invalid base64 encoding", ErrInvalidSignature)
	}
	if len(sig) != ed25519.SignatureSize {
		return Manifest{}, fmt.Errorf("%w: unexpected signature length %d", ErrInvalidSignature, len(sig))
	}
	if !ed25519.Verify(pub, raw, sig) {
		return Manifest{}, ErrInvalidSignature
	}

	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%w: decode failed: %v", ErrInvalidManifest, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Manifest{}, fmt.Errorf("%w: trailing data after manifest JSON", ErrInvalidManifest)
	}
	if err := ValidateManifest(m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}
