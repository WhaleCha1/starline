//go:build ignore

// Command sign-manifest generates, signs, and verifies Ed25519 self-signed
// Starline update manifests (manifest.json), reusing internal/updater.
//
// Usage:
//
//	# Generate a fresh Ed25519 keypair (never commit the private key):
//	go run ./scripts/sign-manifest.go -gen-key -key-out starline-ed25519.key -pubkey-out starline-ed25519.pub
//
//	# Sign manifest.json (private key via -key-file or STARLINE_SIGNING_KEY_BASE64 env):
//	go run ./scripts/sign-manifest.go -version 1.19.0 -key-file starline-ed25519.key -assets-json assets.json -out manifest.json
//
//	# Verify a signed manifest.json:
//	go run ./scripts/sign-manifest.go -verify -in manifest.json -pubkey-file starline-ed25519.pub
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"starline/internal/updater"
)

type assetInput struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	FileName  string `json:"file_name"`
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
	LocalPath string `json:"local_path,omitempty"`
}

func main() {
	genKey := flag.Bool("gen-key", false, "generate a new Ed25519 keypair")
	verify := flag.Bool("verify", false, "verify an existing signed manifest.json")
	force := flag.Bool("force", false, "allow overwriting existing key files with -gen-key")

	keyFile := flag.String("key-file", "", "path to Ed25519 private key file (base64, hex, or PKCS#8 PEM)")
	keyOut := flag.String("key-out", "", "output path for generated private key (base64)")
	pubkeyFile := flag.String("pubkey-file", "", "path to Ed25519 public key file (base64, hex, or PKIX PEM)")
	pubkeyOut := flag.String("pubkey-out", "", "output path for derived/generated public key (base64)")

	version := flag.String("version", "", "manifest release version (semver)")
	publishedAt := flag.String("published-at", "", "RFC3339 publish timestamp (defaults to UTC now)")
	assetsJSON := flag.String("assets-json", "", "path to JSON array of asset definitions")
	inPath := flag.String("in", "", "input signed manifest.json path for -verify")
	outPath := flag.String("out", "", "output path for signed manifest.json")
	flag.Parse()

	var err error
	switch {
	case *genKey && *verify:
		err = errors.New("-gen-key and -verify are mutually exclusive")
	case *genKey:
		err = runGenKey(*keyOut, *pubkeyOut, *force)
	case *verify:
		err = runVerify(*inPath, *pubkeyFile)
	default:
		err = runSign(*version, *publishedAt, *keyFile, *pubkeyOut, *assetsJSON, *outPath)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func runGenKey(keyOut, pubkeyOut string, force bool) error {
	if strings.TrimSpace(keyOut) == "" || strings.TrimSpace(pubkeyOut) == "" {
		return errors.New("-gen-key requires both -key-out and -pubkey-out")
	}
	if !force {
		for _, p := range []string{keyOut, pubkeyOut} {
			if _, err := os.Stat(p); err == nil {
				return fmt.Errorf("refusing to overwrite existing file %s (pass -force to override)", p)
			}
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate ed25519 keypair: %w", err)
	}
	if err := atomicWriteFile(keyOut, []byte(base64.StdEncoding.EncodeToString(priv)+"\n"), 0o600); err != nil {
		return fmt.Errorf("write private key: %w", err)
	}
	if err := atomicWriteFile(pubkeyOut, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o644); err != nil {
		return fmt.Errorf("write public key: %w", err)
	}
	fmt.Fprintf(os.Stdout, "generated ed25519 keypair (private=%s, public=%s)\n", keyOut, pubkeyOut)
	return nil
}

func runVerify(inPath, pubkeyFile string) error {
	if strings.TrimSpace(inPath) == "" || strings.TrimSpace(pubkeyFile) == "" {
		return errors.New("-verify requires both -in and -pubkey-file")
	}
	pub, err := loadPublicKey(pubkeyFile)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	var sm updater.SignedManifest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sm); err != nil {
		return fmt.Errorf("parse signed manifest JSON: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("parse signed manifest JSON: trailing data after envelope")
	}
	m, err := updater.VerifyManifest(pub, sm)
	if err != nil {
		return fmt.Errorf("verify failed: %w", err)
	}
	fmt.Fprintf(os.Stdout, "verified manifest ok (version=%s, assets=%d, published_at=%s)\n",
		m.Version, len(m.Assets), m.PublishedAt)
	return nil
}

func runSign(version, publishedAt, keyFile, pubkeyOut, assetsJSON, outPath string) error {
	if strings.TrimSpace(version) == "" {
		return errors.New("-version is required")
	}
	if strings.TrimSpace(assetsJSON) == "" {
		return errors.New("-assets-json is required")
	}
	if strings.TrimSpace(outPath) == "" {
		return errors.New("-out is required")
	}

	priv, err := loadPrivateKey(keyFile)
	if err != nil {
		return err
	}
	assets, err := loadAssets(assetsJSON)
	if err != nil {
		return err
	}

	ts := strings.TrimSpace(publishedAt)
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	} else if _, err := time.Parse(time.RFC3339, ts); err != nil {
		return fmt.Errorf("invalid -published-at RFC3339 timestamp: %w", err)
	}

	m := updater.Manifest{
		Version:     strings.TrimSpace(version),
		PublishedAt: ts,
		Assets:      assets,
	}
	sm, err := updater.SignManifest(priv, m)
	if err != nil {
		return fmt.Errorf("sign manifest: %w", err)
	}

	// Self-check with derived public key before writing output.
	pub := priv.Public().(ed25519.PublicKey)
	if _, err := updater.VerifyManifest(pub, sm); err != nil {
		return fmt.Errorf("self-verification failed: %w", err)
	}

	// Use compact json.Marshal (not MarshalIndent) so sm.Manifest bytes are not
	// re-formatted and remain byte-for-byte identical to the signed payload.
	encoded, err := json.Marshal(sm)
	if err != nil {
		return fmt.Errorf("marshal signed manifest: %w", err)
	}
	encoded = append(encoded, '\n')

	if err := atomicWriteFile(outPath, encoded, 0o644); err != nil {
		return fmt.Errorf("write signed manifest: %w", err)
	}
	if strings.TrimSpace(pubkeyOut) != "" {
		if err := atomicWriteFile(pubkeyOut, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o644); err != nil {
			return fmt.Errorf("write public key: %w", err)
		}
	}
	fmt.Fprintf(os.Stdout, "signed manifest written to %s (version=%s, assets=%d)\n", outPath, m.Version, len(m.Assets))
	return nil
}

func loadAssets(path string) ([]updater.ManifestAsset, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read assets json: %w", err)
	}
	var inputs []assetInput
	if err := json.Unmarshal(raw, &inputs); err != nil {
		return nil, fmt.Errorf("parse assets json: %w", err)
	}
	if len(inputs) == 0 {
		return nil, errors.New("assets json array is empty")
	}

	out := make([]updater.ManifestAsset, 0, len(inputs))
	for i, in := range inputs {
		fileName := strings.TrimSpace(in.FileName)
		digest := strings.ToLower(strings.TrimSpace(in.SHA256))
		size := in.SizeBytes
		if lp := strings.TrimSpace(in.LocalPath); lp != "" {
			computedDigest, computedSize, err := hashFileSHA256(lp)
			if err != nil {
				return nil, fmt.Errorf("asset[%d] local_path: %w", i, err)
			}
			if fileName == "" {
				fileName = filepath.Base(lp)
			}
			if digest != "" && digest != computedDigest {
				return nil, fmt.Errorf("asset[%d] sha256 mismatch against local_path", i)
			}
			if size > 0 && size != computedSize {
				return nil, fmt.Errorf("asset[%d] size_bytes mismatch against local_path", i)
			}
			digest = computedDigest
			size = computedSize
		}
		out = append(out, updater.ManifestAsset{
			OS:        strings.TrimSpace(in.OS),
			Arch:      strings.TrimSpace(in.Arch),
			FileName:  fileName,
			URL:       strings.TrimSpace(in.URL),
			SHA256:    digest,
			SizeBytes: size,
		})
	}
	return out, nil
}

func hashFileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func loadPrivateKey(keyFile string) (ed25519.PrivateKey, error) {
	var raw string
	switch {
	case strings.TrimSpace(keyFile) != "":
		b, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("read private key file: %w", err)
		}
		raw = strings.TrimSpace(string(b))
	case strings.TrimSpace(os.Getenv("STARLINE_SIGNING_KEY_BASE64")) != "":
		raw = strings.TrimSpace(os.Getenv("STARLINE_SIGNING_KEY_BASE64"))
	default:
		return nil, errors.New("private key required via -key-file or STARLINE_SIGNING_KEY_BASE64")
	}
	if raw == "" {
		return nil, errors.New("private key input is empty")
	}

	// Never echo raw key bytes in any error message.
	if strings.HasPrefix(raw, "-----BEGIN ") {
		block, _ := pem.Decode([]byte(raw))
		if block == nil {
			return nil, errors.New("invalid PEM private key")
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errors.New("failed to parse PKCS#8 PEM private key")
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("PEM private key is not Ed25519")
		}
		return priv, nil
	}

	keyBytes, err := decodeKeyBytes(raw)
	if err != nil {
		return nil, errors.New("private key must be base64, hex, or PKCS#8 PEM")
	}
	switch len(keyBytes) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(keyBytes), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(keyBytes), nil
	default:
		return nil, fmt.Errorf("unexpected ed25519 private key length %d (want 32-byte seed or 64-byte key)", len(keyBytes))
	}
}

func loadPublicKey(path string) (ed25519.PublicKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read public key file: %w", err)
	}
	raw := strings.TrimSpace(string(b))
	if raw == "" {
		return nil, errors.New("public key file is empty")
	}
	if strings.HasPrefix(raw, "-----BEGIN ") {
		block, _ := pem.Decode([]byte(raw))
		if block == nil {
			return nil, errors.New("invalid PEM public key")
		}
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, errors.New("failed to parse PKIX PEM public key")
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return nil, errors.New("PEM public key is not Ed25519")
		}
		return pub, nil
	}
	keyBytes, err := decodeKeyBytes(raw)
	if err != nil {
		return nil, errors.New("public key must be base64, hex, or PKIX PEM")
	}
	if len(keyBytes) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("unexpected ed25519 public key length %d (want 32)", len(keyBytes))
	}
	return ed25519.PublicKey(keyBytes), nil
}

func decodeKeyBytes(raw string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil {
		return b, nil
	}
	if b, err := hex.DecodeString(raw); err == nil {
		return b, nil
	}
	return nil, errors.New("invalid encoding")
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".starline-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		// On Windows Chmod may be a no-op for group/other bits; ignore only if unsupported.
		_ = err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
