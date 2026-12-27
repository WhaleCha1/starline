// Package coreinstall installs one vetted Windows Mihomo release on first use.
// Updates to an existing installation belong to the signed updater.
package coreinstall

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"starline/internal/netguard"
)

// Update these together from the official GitHub release asset and its contents.
const (
	Version         = "v1.19.36"
	ArchiveName     = "mihomo-windows-amd64-compatible-" + Version + ".zip"
	DownloadURL     = "https://github.com/MetaCubeX/mihomo/releases/download/" + Version + "/" + ArchiveName
	SHA256          = "db4f54de11ebc2e8dcfeb1fe5bee722a4cdcafe66c5f79fc652a55ad98911609"
	BinarySHA256    = "b52a72e207ada0074425e75e7bdf8c0cfdf30d5db507a6d9bc52acd7efa1a74b"
	MaxArchiveBytes = 24858510
	binaryBytes     = 67561984
	entryName       = "mihomo-windows-amd64-compatible.exe"
	target          = "mihomo.exe"
)

var (
	ErrUnsupported      = errors.New("Mihomo setup requires Windows amd64")
	ErrUnsafePath       = errors.New("unsafe Mihomo installation path")
	ErrAlreadyInstalled = errors.New("Mihomo already exists")
	ErrInvalidArchive   = errors.New("invalid Mihomo archive")
	ErrDownload         = errors.New("Mihomo download failed")
)

// Install never launches a process or overwrites an existing binary.
// A nil archive selects the pinned upstream URL.
func Install(ctx context.Context, dataDir string, archive io.Reader) error {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return ErrUnsupported
	}
	return install(ctx, dataDir, archive)
}

func install(ctx context.Context, dataDir string, archive io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(dataDir) {
		return ErrUnsafePath
	}
	dataDir = filepath.Clean(dataDir)
	for dir := dataDir; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || reparse(info) {
			return ErrUnsafePath
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	if err := data.Mkdir("core", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := data.Lstat("core")
	if err != nil || !info.IsDir() || reparse(info) {
		return ErrUnsafePath
	}
	core, err := data.OpenRoot("core")
	if err != nil {
		return err
	}
	defer core.Close()
	if info, err := core.Lstat(target); err == nil {
		if !info.Mode().IsRegular() || reparse(info) {
			return ErrUnsafePath
		}
		return ErrAlreadyInstalled
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	online := archive == nil
	if online {
		client := netguard.NewSafeHTTPClient(netguard.Options{Timeout: 3 * time.Minute})
		defer client.CloseIdleConnections()
		body, err := download(ctx, client)
		if err != nil {
			return err
		}
		defer body.Close()
		archive = body
	}
	// Read exactly the pinned number of bytes plus a one-byte overflow probe.
	buf := make([]byte, MaxArchiveBytes+1)
	n, err := io.ReadFull(archive, buf)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if online && n < MaxArchiveBytes {
		return fmt.Errorf("%w: incomplete response", ErrDownload)
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: read failed", ErrInvalidArchive)
	}
	if n != MaxArchiveBytes || fmt.Sprintf("%x", sha256.Sum256(buf[:n])) != SHA256 {
		return fmt.Errorf("%w: size or SHA-256 mismatch", ErrInvalidArchive)
	}
	return extract(ctx, core, buf[:n])
}

func download(ctx context.Context, client *http.Client) (io.ReadCloser, error) {
	check := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		u := req.URL
		if u.Scheme != "https" || u.User != nil || (u.Host != "release-assets.githubusercontent.com" && u.Host != "github.com" && u.Host != "objects.githubusercontent.com") {
			return ErrDownload
		}
		return check(req, via)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, DownloadURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Redirect errors can contain a signed asset URL.
		return nil, ErrDownload
	}
	if resp.StatusCode != http.StatusOK || (resp.ContentLength >= 0 && resp.ContentLength != MaxArchiveBytes) {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: unexpected response (HTTP %d)", ErrDownload, resp.StatusCode)
	}
	return resp.Body, nil
}

func extract(ctx context.Context, core *os.Root, buf []byte) error {
	z, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
	if err != nil || len(z.File) != 1 {
		return ErrInvalidArchive
	}
	entry := z.File[0]
	if entry.Name != entryName || !entry.Mode().IsRegular() || entry.UncompressedSize64 != binaryBytes {
		return ErrInvalidArchive
	}
	r, err := entry.Open()
	if err != nil {
		return ErrInvalidArchive
	}
	defer r.Close()
	tmp := ".mihomo-" + rand.Text() + ".tmp"
	f, err := core.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	defer core.Remove(tmp)
	err = writeBinary(f, r)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish(core, tmp)
}

func writeBinary(f *os.File, r io.Reader) error {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, binaryBytes+1))
	if err != nil {
		return fmt.Errorf("extract Mihomo: %w", err)
	}
	if n != binaryBytes || fmt.Sprintf("%x", h.Sum(nil)) != BinarySHA256 {
		return ErrInvalidArchive
	}
	exe, err := pe.NewFile(f)
	if err != nil {
		return ErrInvalidArchive
	}
	defer exe.Close()
	if _, ok := exe.OptionalHeader.(*pe.OptionalHeader64); !ok || exe.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || exe.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || exe.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		return ErrInvalidArchive
	}
	return f.Sync()
}

func publish(core *os.Root, tmp string) error {
	err := moveNoReplace(core, tmp)
	if errors.Is(err, os.ErrExist) {
		return ErrAlreadyInstalled
	}
	return err
}
