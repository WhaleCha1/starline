package svcproto

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	// DefaultPipeName is the default Windows Named Pipe path for starline-svc.
	DefaultPipeName = `\\.\pipe\starline-svc`

	// DefaultControllerPort is the default preferred loopback port for Mihomo's external-controller.
	DefaultControllerPort = 9097

	// ProtocolVersion identifies the current starline-svc IPC protocol revision.
	ProtocolVersion = 1

	// MaxFrameBytes bounds a single JSON-line IPC request or response frame (4 MiB).
	MaxFrameBytes = 4 << 20

	// FrameReadBufferSize is the recommended bufio.Reader buffer size for IPC frame reads.
	FrameReadBufferSize = 64 * 1024
)

// Whitelisted IPC method names. Arbitrary executable paths, CLI flags, URLs,
// or script execution methods are strictly forbidden.
const (
	MethodStatus        = "status"
	MethodStart         = "start"
	MethodStop          = "stop"
	MethodReload        = "reload"
	MethodSetTUN        = "set_tun"
	MethodUpgradeKernel = "upgrade_kernel"
	MethodUWPExempt     = "uwp_exempt"
)

// Machine-readable response error codes.
const (
	CodeInvalidRequest     = "invalid_request"
	CodeUnauthorizedMethod = "unauthorized_method"
	CodeFrameTooLarge      = "frame_too_large"
	CodeSanitizeRejected   = "sanitize_rejected"
	CodePreflightFailed    = "preflight_failed"
	CodeNotRunning         = "not_running"
	CodePortInUse          = "port_in_use"
	CodeAccessDenied       = "access_denied"
	CodeUnavailable        = "unavailable"
	CodeInternal           = "internal"
)

var (
	// ErrFrameTooLarge indicates a serialized frame exceeded MaxFrameBytes.
	ErrFrameTooLarge = errors.New("ipc frame exceeds maximum allowed size")
	// ErrUnauthorizedMethod indicates a method is outside the static whitelist.
	ErrUnauthorizedMethod = errors.New("unauthorized ipc method")

	semverPattern = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	pfnPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// AllowedMethods returns the complete static whitelist of supported IPC methods.
func AllowedMethods() []string {
	return []string{
		MethodStatus,
		MethodStart,
		MethodStop,
		MethodReload,
		MethodSetTUN,
		MethodUpgradeKernel,
		MethodUWPExempt,
	}
}

// IsAllowedMethod reports whether method is in the strict IPC method whitelist.
func IsAllowedMethod(method string) bool {
	switch method {
	case MethodStatus,
		MethodStart,
		MethodStop,
		MethodReload,
		MethodSetTUN,
		MethodUpgradeKernel,
		MethodUWPExempt:
		return true
	default:
		return false
	}
}

// Request is a single JSON-line IPC request envelope.
type Request struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is a single JSON-line IPC response envelope.
type Response struct {
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Code   string          `json:"code,omitempty"`
}

// StartParams carries sanitized configuration bytes pushed over the Named Pipe.
// Callers never pass executable paths, CLI flags, URLs, or scripts.
type StartParams struct {
	YAML      []byte `json:"yaml,omitempty"`
	MixedPort int    `json:"mixed_port,omitempty"`
	EnableTUN *bool  `json:"enable_tun,omitempty"`
}

// ReloadParams carries configuration YAML bytes pushed over the Named Pipe.
type ReloadParams struct {
	YAML []byte `json:"yaml"`
}

// SetTUNParams toggles TUN mode inside the privileged service.
type SetTUNParams struct {
	Enabled bool `json:"enabled"`
}

// UpgradeKernelParams requests a signed kernel upgrade strictly by version string.
// Arbitrary URLs or filesystem paths are forbidden.
type UpgradeKernelParams struct {
	Version string `json:"version"`
}

// UWPExemptParams manages Windows CheckNetIsolation loopback exemption for a UWP package family.
type UWPExemptParams struct {
	PackageFamily string `json:"package_family"`
	Enable        bool   `json:"enable"`
}

// StatusResult reports the live state of the service-managed Mihomo kernel.
// Secret is an ephemeral per-start credential returned exclusively over the
// authenticated Named Pipe and MUST NEVER be written to logs.
type StatusResult struct {
	Running         bool     `json:"running"`
	State           string   `json:"state"`
	PID             int      `json:"pid,omitempty"`
	ControllerURL   string   `json:"controller_url,omitempty"`
	Secret          string   `json:"secret,omitempty"`
	MixedPort       int      `json:"mixed_port,omitempty"`
	TUNEnabled      bool     `json:"tun_enabled"`
	KernelVersion   string   `json:"kernel_version,omitempty"`
	Meta            bool     `json:"meta,omitempty"`
	LastError       string   `json:"last_error,omitempty"`
	ServiceVersion  string   `json:"service_version,omitempty"`
	ProtocolVersion int      `json:"protocol_version,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

// UpgradeKernelResult reports the outcome of a signed kernel upgrade request.
type UpgradeKernelResult struct {
	Version         string `json:"version"`
	PreviousVersion string `json:"previous_version,omitempty"`
	Applied         bool   `json:"applied"`
}

// UWPExemptResult reports the outcome of a UWP loopback exemption request.
type UWPExemptResult struct {
	PackageFamily string `json:"package_family"`
	Enabled       bool   `json:"enabled"`
	Message       string `json:"message,omitempty"`
}

// ValidateRequest verifies request envelope invariants including the method whitelist.
func ValidateRequest(req Request) error {
	if len(req.ID) > 128 {
		return errors.New("request id exceeds 128 characters")
	}
	if strings.ContainsAny(req.ID, "\r\n\x00") {
		return errors.New("request id contains invalid control characters")
	}
	if !IsAllowedMethod(req.Method) {
		return fmt.Errorf("%w: %q", ErrUnauthorizedMethod, req.Method)
	}
	return nil
}

// ValidateSemver strictly validates a release version string (no URLs or paths).
func ValidateSemver(v string) error {
	s := strings.TrimSpace(v)
	if s == "" {
		return errors.New("version is required")
	}
	if len(s) > 64 {
		return errors.New("version exceeds 64 characters")
	}
	if !semverPattern.MatchString(s) {
		return fmt.Errorf("invalid semver version %q", s)
	}
	return nil
}

// ValidatePackageFamilyName strictly validates a Windows UWP PackageFamilyName
// so it can never inject shell metacharacters or flags into CheckNetIsolation.
func ValidatePackageFamilyName(pfn string) error {
	s := strings.TrimSpace(pfn)
	if s == "" {
		return errors.New("package_family is required")
	}
	if strings.Contains(s, "..") {
		return fmt.Errorf("invalid package_family %q", s)
	}
	if !pfnPattern.MatchString(s) {
		return fmt.Errorf("invalid package_family %q", s)
	}
	return nil
}

// DecodeStrict decodes JSON bytes into dst while rejecting unknown fields and trailing data.
func DecodeStrict(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

// NewOKResponse builds a successful IPC response envelope.
func NewOKResponse(id string, result any) (Response, error) {
	if result == nil {
		return Response{ID: id, OK: true}, nil
	}
	b, err := json.Marshal(result)
	if err != nil {
		return Response{}, err
	}
	return Response{ID: id, OK: true, Result: b}, nil
}

// NewErrorResponse builds a failed IPC response envelope.
func NewErrorResponse(id, code, msg string) Response {
	if code == "" {
		code = CodeInternal
	}
	return Response{
		ID:    id,
		OK:    false,
		Code:  code,
		Error: msg,
	}
}

// WriteFrame serializes v as a single newline-terminated JSON frame bounded by MaxFrameBytes.
func WriteFrame(w io.Writer, v any) error {
	return WriteFrameLimit(w, v, MaxFrameBytes)
}

// WriteFrameLimit serializes v as a single newline-terminated JSON frame bounded by maxBytes.
func WriteFrameLimit(w io.Writer, v any, maxBytes int) error {
	if maxBytes <= 0 {
		maxBytes = MaxFrameBytes
	}
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal ipc frame: %w", err)
	}
	// +1 for trailing newline delimiter.
	if len(data)+1 > maxBytes {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(data)+1, maxBytes)
	}
	frame := make([]byte, len(data)+1)
	copy(frame, data)
	frame[len(data)] = '\n'
	for len(frame) > 0 {
		n, writeErr := w.Write(frame)
		if writeErr != nil {
			return writeErr
		}
		frame = frame[n:]
	}
	return nil
}

// ReadFrameBuffered reads a single newline-terminated JSON frame from r bounded by maxBytes.
// It uses ReadSlice('\n') to avoid single-byte syscalls while preserving unread bytes for
// consecutive frames on the same *bufio.Reader. Returned slices do not alias r's buffer.
func ReadFrameBuffered(r *bufio.Reader, maxBytes int) ([]byte, error) {
	if r == nil {
		return nil, errors.New("ipc frame reader is nil")
	}
	if maxBytes <= 0 {
		maxBytes = MaxFrameBytes
	}
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if err == nil {
			if len(frag) > 0 && frag[len(frag)-1] == '\n' {
				frag = frag[:len(frag)-1]
			}
			if len(frag) > maxBytes-len(buf) {
				return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, maxBytes)
			}
			if len(buf) == 0 {
				trimmed := bytes.TrimRight(frag, "\r")
				out := make([]byte, len(trimmed))
				copy(out, trimmed)
				return out, nil
			}
			buf = append(buf, frag...)
			return bytes.TrimRight(buf, "\r"), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(frag) > maxBytes-len(buf) {
				return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, maxBytes)
			}
			buf = append(buf, frag...)
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(frag) > 0 {
				if len(frag) > maxBytes-len(buf) {
					return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, maxBytes)
				}
				if len(buf) == 0 {
					trimmed := bytes.TrimRight(frag, "\r")
					out := make([]byte, len(trimmed))
					copy(out, trimmed)
					return out, nil
				}
				buf = append(buf, frag...)
				return bytes.TrimRight(buf, "\r"), nil
			}
			if len(buf) == 0 {
				return nil, io.EOF
			}
			return bytes.TrimRight(buf, "\r"), nil
		}
		return nil, err
	}
}

// ReadFrame reads a single newline-terminated JSON frame bounded by MaxFrameBytes.
// When r is a *bufio.Reader it delegates to ReadFrameBuffered for fast buffered reads.
// For unbuffered readers it avoids reading past '\n' so consecutive frames are never lost,
// and fails closed without buffering unbounded bytes when a peer omits the delimiter.
func ReadFrame(r io.Reader, maxBytes int) ([]byte, error) {
	if br, ok := r.(*bufio.Reader); ok {
		return ReadFrameBuffered(br, maxBytes)
	}
	if maxBytes <= 0 {
		maxBytes = MaxFrameBytes
	}
	buf := make([]byte, 0, 1024)
	if br, ok := r.(io.ByteReader); ok {
		for {
			ch, err := br.ReadByte()
			if err == nil {
				if ch == '\n' {
					return bytes.TrimRight(buf, "\r"), nil
				}
				if len(buf)+1 > maxBytes {
					return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, maxBytes)
				}
				buf = append(buf, ch)
				continue
			}
			if errors.Is(err, io.EOF) {
				if len(buf) == 0 {
					return nil, io.EOF
				}
				return bytes.TrimRight(buf, "\r"), nil
			}
			return nil, err
		}
	}
	var b [1]byte
	for {
		n, err := r.Read(b[:])
		if n > 0 {
			ch := b[0]
			if ch == '\n' {
				return bytes.TrimRight(buf, "\r"), nil
			}
			if len(buf)+1 > maxBytes {
				return nil, fmt.Errorf("%w: exceeds %d bytes", ErrFrameTooLarge, maxBytes)
			}
			buf = append(buf, ch)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(buf) == 0 {
					return nil, io.EOF
				}
				return bytes.TrimRight(buf, "\r"), nil
			}
			return nil, err
		}
	}
}
