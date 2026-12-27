package apiclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"starline/internal/config"
)

// Client is a pure HTTP thin client for the starline daemon control plane.
// It never acquires the daemon Named Mutex or touches SQLite directly.
type Client struct {
	baseURL    string
	authToken  string
	httpClient *http.Client
	sseClient  *http.Client
}

// ResolveToken resolves the daemon auth token from STARLINE_AUTH_TOKEN or the token file.
// A missing default token file is ignored; an explicitly specified missing token file fails with ExitAuthFail.
func ResolveToken(tokenFile string) (string, error) {
	if envTok := strings.TrimSpace(os.Getenv("STARLINE_AUTH_TOKEN")); envTok != "" {
		return envTok, nil
	}
	explicit := strings.TrimSpace(tokenFile) != ""
	path := strings.TrimSpace(tokenFile)
	if !explicit {
		path = config.DefaultTokenFile(config.DefaultRunDir(config.DefaultDataDir()))
	}
	tok, err := config.ReadTokenFile(path)
	if err != nil {
		if !explicit && errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", WrapExitErr(ExitAuthFail, fmt.Sprintf("read token file %s", path), err)
	}
	return tok, nil
}

// New creates a Client without an auth token.
func New(baseURL string, timeout time.Duration) (*Client, error) {
	return NewWithToken(baseURL, timeout, "")
}

// NewWithToken creates a Client targeting baseURL with an optional Bearer token.
func NewWithToken(baseURL string, timeout time.Duration, authToken string) (*Client, error) {
	raw := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if raw == "" {
		raw = "http://127.0.0.1:9099"
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, ExitErr(ExitBadArgs, "invalid --addr %q (expected http(s)://host:port)", baseURL)
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		baseURL:    raw,
		authToken:  strings.TrimSpace(authToken),
		httpClient: &http.Client{Timeout: timeout},
		sseClient:  &http.Client{Timeout: 0},
	}, nil
}

func (c *Client) buildURL(path string, query url.Values) string {
	var b strings.Builder
	b.WriteString(c.baseURL)
	if !strings.HasPrefix(path, "/") {
		b.WriteByte('/')
	}
	b.WriteString(path)
	if len(query) > 0 {
		b.WriteByte('?')
		b.WriteString(query.Encode())
	}
	return b.String()
}

// JSON is the default for mutations. Binary uploads override Content-Type.
func (c *Client) applyAuthAndJSONHeaders(req *http.Request, method, accept string) {
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Del("Origin")
	}
}

// DoJSON executes an HTTP request and optionally decodes JSON into out.
func (c *Client) DoJSON(ctx context.Context, method, path string, query url.Values, bodyObj any, out any) (int, []byte, error) {
	status, data, _, err := c.DoJSONWithHeaders(ctx, method, path, query, nil, bodyObj, out)
	return status, data, err
}

// DoJSONWithHeaders executes an HTTP request with optional extra request headers,
// returning response status, raw body bytes, response headers, and any classified CLI error.
func (c *Client) DoJSONWithHeaders(ctx context.Context, method, path string, query url.Values, headers http.Header, bodyObj any, out any) (int, []byte, http.Header, error) {
	var reqBody io.Reader
	if bodyObj != nil {
		raw, err := json.Marshal(bodyObj)
		if err != nil {
			return 0, nil, nil, WrapExitErr(ExitBadArgs, "encode request body", err)
		}
		reqBody = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.buildURL(path, query), reqBody)
	if err != nil {
		return 0, nil, nil, WrapExitErr(ExitBadArgs, "build request", err)
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	c.applyAuthAndJSONHeaders(req, method, "application/json")
	return c.doJSONRequest(req, path, out)
}

// UploadZIP streams a bounded local archive without transmitting its filename.
func (c *Client) UploadZIP(ctx context.Context, path string, archive io.Reader, size int64, out any) ([]byte, error) {
	if archive == nil || size <= 0 || size > 32<<20 {
		return nil, ValidateArgsErr("expected a non-empty ZIP up to 32 MiB")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.buildURL(path, nil), io.LimitReader(archive, size))
	if err != nil {
		return nil, WrapExitErr(ExitBadArgs, "build ZIP upload", err)
	}
	req.ContentLength = size
	c.applyAuthAndJSONHeaders(req, req.Method, "application/json")
	req.Header.Set("Content-Type", "application/zip")
	_, data, _, err := c.doJSONRequest(req, path, out)
	return data, err
}

func (c *Client) doJSONRequest(req *http.Request, path string, out any) (int, []byte, http.Header, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, classifyTransportErr(err, c.baseURL)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, resp.Header.Clone(), classifyTransportErr(err, c.baseURL)
	}

	if resp.StatusCode >= 400 {
		msg, apiCode := extractAPIErrorAndCode(data, resp.Status)
		return resp.StatusCode, data, resp.Header.Clone(), classifyHTTPResponseErrWithCode(resp.StatusCode, path, msg, apiCode, resp.Header.Get("Retry-After"))
	}

	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, data, resp.Header.Clone(), WrapExitErr(ExitRuntimeErr, fmt.Sprintf("decode response from %s %s", req.Method, path), err)
		}
	}
	return resp.StatusCode, data, resp.Header.Clone(), nil
}

// DownloadZIP executes a request expecting application/zip and writes the body into dst.
func (c *Client) DownloadZIP(ctx context.Context, method, path string, bodyObj any, dst io.Writer) (int64, string, error) {
	var reqBody io.Reader
	if bodyObj != nil {
		raw, err := json.Marshal(bodyObj)
		if err != nil {
			return 0, "", WrapExitErr(ExitBadArgs, "encode request body", err)
		}
		reqBody = bytes.NewReader(raw)
	} else if method != http.MethodGet && method != http.MethodHead {
		reqBody = bytes.NewReader([]byte("{}"))
	}

	req, err := http.NewRequestWithContext(ctx, method, c.buildURL(path, nil), reqBody)
	if err != nil {
		return 0, "", WrapExitErr(ExitBadArgs, "build request", err)
	}
	c.applyAuthAndJSONHeaders(req, method, "application/zip, application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, "", classifyTransportErr(err, c.baseURL)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		msg, apiCode := extractAPIErrorAndCode(data, resp.Status)
		return 0, "", classifyHTTPResponseErrWithCode(resp.StatusCode, path, msg, apiCode, resp.Header.Get("Retry-After"))
	}

	n, err := io.Copy(dst, io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return n, "", WrapExitErr(ExitRuntimeErr, "stream diagnostic bundle", err)
	}
	return n, resp.Header.Get("Content-Disposition"), nil
}

// SSEEvent represents a parsed Server-Sent Events frame.
type SSEEvent struct {
	ID    string
	Event string
	Data  []byte
}

// StreamSSE connects to an SSE endpoint and invokes onData for each regular `data:` payload.
// Frames with `event: dropped` are skipped so they are never mixed into regular data lines;
// use StreamSSEEvents to inspect `id:`, `event:`, and `dropped` frames.
func (c *Client) StreamSSE(ctx context.Context, path string, query url.Values, onData func([]byte) error) error {
	return c.StreamSSEEvents(ctx, path, query, func(ev SSEEvent) error {
		if ev.Event == "dropped" || len(ev.Data) == 0 {
			return nil
		}
		return onData(ev.Data)
	})
}

// StreamSSEEvents connects to an SSE endpoint and parses full SSE frames (`id:`, `event:`, multi-line `data:`).
func (c *Client) StreamSSEEvents(ctx context.Context, path string, query url.Values, onEvent func(SSEEvent) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.buildURL(path, query), nil)
	if err != nil {
		return WrapExitErr(ExitBadArgs, "build SSE request", err)
	}
	c.applyAuthAndJSONHeaders(req, http.MethodGet, "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := c.sseClient.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		return classifyTransportErr(err, c.baseURL)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		msg, apiCode := extractAPIErrorAndCode(body, resp.Status)
		return classifyHTTPResponseErrWithCode(resp.StatusCode, path, msg, apiCode, resp.Header.Get("Retry-After"))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var (
		eventID   string
		eventType string
		dataLines []string
	)
	reset := func() {
		eventID = ""
		eventType = ""
		dataLines = dataLines[:0]
	}
	flush := func() error {
		if len(dataLines) == 0 && eventType == "" {
			reset()
			return nil
		}
		ev := SSEEvent{
			ID:    eventID,
			Event: eventType,
		}
		if len(dataLines) > 0 {
			ev.Data = []byte(strings.Join(dataLines, "\n"))
		}
		reset()
		if onEvent == nil {
			return nil
		}
		return onEvent(ev)
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE comment / keepalive ping.
			continue
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			if !strings.ContainsRune(value, 0) {
				eventID = value
			}
		case "event":
			eventType = value
		case "data":
			dataLines = append(dataLines, value)
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		return classifyTransportErr(err, c.baseURL)
	}
	return nil
}

func classifyTransportErr(err error, addr string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return WrapExitErr(ExitTimeout, "request timed out", err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return WrapExitErr(ExitTimeout, "request timed out", err)
	}
	return WrapExitErr(ExitUnreachable, fmt.Sprintf("starline unreachable at %s", addr), err)
}

func classifyHTTPErr(status int, path, msg string) error {
	return classifyHTTPResponseErrWithCode(status, path, msg, "", "")
}

func classifyHTTPResponseErr(status int, path, msg, retryAfter string) error {
	return classifyHTTPResponseErrWithCode(status, path, msg, "", retryAfter)
}

func classifyHTTPResponseErrWithCode(status int, path, msg, apiCode, retryAfter string) error {
	switch status {
	case http.StatusBadRequest:
		if IsConfirmMessage(msg) || strings.EqualFold(apiCode, "confirm_required") {
			return ExitErr(ExitConfirmRefused, "%s", msg)
		}
		return ExitErr(ExitBadArgs, "%s", msg)
	case http.StatusUnauthorized, http.StatusForbidden:
		return ExitErr(ExitAuthFail, "%s", msg)
	case http.StatusConflict:
		switch strings.ToLower(strings.TrimSpace(apiCode)) {
		case "check_failed":
			return ExitErr(ExitValidationFail, "%s", msg)
		case "port_in_use", "etag_mismatch", "service_unavailable", "tun_conflict", "kernel_not_running", "uac_cancelled", "binary_not_found", "service_installer_unavailable":
			return ExitErr(ExitBusy, "%s", msg)
		}
		if apiCode == "" && (strings.Contains(path, "/config/publish") || strings.Contains(path, "/activate")) {
			if !strings.Contains(strings.ToLower(msg), "port") {
				return ExitErr(ExitValidationFail, "%s", msg)
			}
		}
		return ExitErr(ExitBusy, "%s", msg)
	case http.StatusLocked, http.StatusPreconditionFailed:
		return ExitErr(ExitBusy, "%s", msg)
	case http.StatusUnprocessableEntity:
		return ExitErr(ExitValidationFail, "%s", msg)
	case http.StatusTooManyRequests:
		if secs, ok := parseRetryAfterSeconds(retryAfter); ok {
			if secs == 0 {
				return ExitErr(ExitBusy, "%s (rate limited; retry immediately)", msg)
			}
			return ExitErr(ExitBusy, "%s (rate limited; retry after %ds)", msg, secs)
		}
		return ExitErr(ExitBusy, "%s (rate limited / cooldown)", msg)
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return ExitErr(ExitUnreachable, "%s", msg)
	case http.StatusGatewayTimeout, http.StatusRequestTimeout:
		return ExitErr(ExitTimeout, "%s", msg)
	default:
		return ExitErr(ExitRuntimeErr, "%s", msg)
	}
}

func parseRetryAfterSeconds(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	secs, err := strconv.Atoi(trimmed)
	if err != nil || secs < 0 {
		return 0, false
	}
	return secs, true
}

func extractAPIError(body []byte, fallback string) string {
	msg, _ := extractAPIErrorAndCode(body, fallback)
	return msg
}

func extractAPIErrorAndCode(body []byte, fallback string) (string, string) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 {
		var m map[string]any
		if json.Unmarshal(trimmed, &m) == nil {
			code := ""
			if c, ok := m["code"].(string); ok {
				code = strings.TrimSpace(c)
			}
			for _, k := range []string{"error", "message", "detail", "error_summary", "reload_error"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v), code
				}
			}
			if code != "" {
				return code, code
			}
		}
		s := string(trimmed)
		if len(s) > 240 {
			s = s[:240] + "..."
		}
		return s, ""
	}
	return fallback, ""
}
