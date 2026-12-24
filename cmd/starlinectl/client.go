package main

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
	"strings"
	"time"

	"starline/internal/config"
)

// apiClient is a pure HTTP thin client for the starline daemon control plane.
// It never acquires the daemon Named Mutex or touches SQLite directly.
type apiClient struct {
	baseURL    string
	authToken  string
	httpClient *http.Client
	sseClient  *http.Client
}

func resolveClientToken(tokenFile string) (string, error) {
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
		return "", wrapExitErr(ExitAuthFail, fmt.Sprintf("read token file %s", path), err)
	}
	return tok, nil
}

func newAPIClientWithToken(baseURL string, timeout time.Duration, authToken string) (*apiClient, error) {
	raw := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if raw == "" {
		raw = "http://127.0.0.1:9099"
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, exitErr(ExitBadArgs, "invalid --addr %q (expected http(s)://host:port)", baseURL)
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &apiClient{
		baseURL:    raw,
		authToken:  strings.TrimSpace(authToken),
		httpClient: &http.Client{Timeout: timeout},
		sseClient:  &http.Client{Timeout: 0},
	}, nil
}

func (c *apiClient) buildURL(path string, query url.Values) string {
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

func (c *apiClient) applyAuthAndJSONHeaders(req *http.Request, method, accept string) {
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

func (c *apiClient) doJSON(ctx context.Context, method, path string, query url.Values, bodyObj any, out any) (int, []byte, error) {
	var reqBody io.Reader
	if bodyObj != nil {
		raw, err := json.Marshal(bodyObj)
		if err != nil {
			return 0, nil, wrapExitErr(ExitBadArgs, "encode request body", err)
		}
		reqBody = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.buildURL(path, query), reqBody)
	if err != nil {
		return 0, nil, wrapExitErr(ExitBadArgs, "build request", err)
	}
	c.applyAuthAndJSONHeaders(req, method, "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, classifyTransportErr(err, c.baseURL)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, classifyTransportErr(err, c.baseURL)
	}

	if resp.StatusCode >= 400 {
		msg := extractAPIError(data, resp.Status)
		return resp.StatusCode, data, classifyHTTPErr(resp.StatusCode, path, msg)
	}

	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, data, wrapExitErr(ExitRuntimeErr, fmt.Sprintf("decode response from %s %s", method, path), err)
		}
	}
	return resp.StatusCode, data, nil
}

// downloadZIP executes a POST request expecting application/zip and writes the body into dst.
func (c *apiClient) downloadZIP(ctx context.Context, method, path string, bodyObj any, dst io.Writer) (int64, string, error) {
	var reqBody io.Reader
	if bodyObj != nil {
		raw, err := json.Marshal(bodyObj)
		if err != nil {
			return 0, "", wrapExitErr(ExitBadArgs, "encode request body", err)
		}
		reqBody = bytes.NewReader(raw)
	} else if method != http.MethodGet && method != http.MethodHead {
		reqBody = bytes.NewReader([]byte("{}"))
	}

	req, err := http.NewRequestWithContext(ctx, method, c.buildURL(path, nil), reqBody)
	if err != nil {
		return 0, "", wrapExitErr(ExitBadArgs, "build request", err)
	}
	c.applyAuthAndJSONHeaders(req, method, "application/zip, application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, "", classifyTransportErr(err, c.baseURL)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		return 0, "", classifyHTTPErr(resp.StatusCode, path, extractAPIError(data, resp.Status))
	}

	n, err := io.Copy(dst, io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return n, "", wrapExitErr(ExitRuntimeErr, "stream diagnostic bundle", err)
	}
	return n, resp.Header.Get("Content-Disposition"), nil
}

func (c *apiClient) streamSSE(ctx context.Context, path string, query url.Values, onData func([]byte) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.buildURL(path, query), nil)
	if err != nil {
		return wrapExitErr(ExitBadArgs, "build SSE request", err)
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
		return classifyHTTPErr(resp.StatusCode, path, extractAPIError(body, resp.Status))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var dataLines []string
	flush := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		payload := []byte(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		return onData(payload)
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
			continue
		}
		if strings.HasPrefix(line, "data:") {
			part := strings.TrimPrefix(line, "data:")
			part = strings.TrimPrefix(part, " ")
			dataLines = append(dataLines, part)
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
		return wrapExitErr(ExitTimeout, "request timed out", err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return wrapExitErr(ExitTimeout, "request timed out", err)
	}
	return wrapExitErr(ExitUnreachable, fmt.Sprintf("starline unreachable at %s", addr), err)
}

func classifyHTTPErr(status int, path, msg string) error {
	switch status {
	case http.StatusBadRequest:
		if isConfirmMessage(msg) {
			return exitErr(ExitConfirmRefused, "%s", msg)
		}
		return exitErr(ExitBadArgs, "%s", msg)
	case http.StatusUnauthorized, http.StatusForbidden:
		return exitErr(ExitAuthFail, "%s", msg)
	case http.StatusConflict:
		if strings.Contains(path, "/config/publish") || strings.Contains(path, "/activate") {
			if !strings.Contains(strings.ToLower(msg), "port") {
				return exitErr(ExitValidationFail, "%s", msg)
			}
		}
		return exitErr(ExitBusy, "%s", msg)
	case http.StatusLocked:
		return exitErr(ExitBusy, "%s", msg)
	case http.StatusUnprocessableEntity:
		return exitErr(ExitValidationFail, "%s", msg)
	case http.StatusTooManyRequests:
		return exitErr(ExitRuntimeErr, "%s (rate limited / cooldown)", msg)
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return exitErr(ExitUnreachable, "%s", msg)
	case http.StatusGatewayTimeout, http.StatusRequestTimeout:
		return exitErr(ExitTimeout, "%s", msg)
	default:
		return exitErr(ExitRuntimeErr, "%s", msg)
	}
}

func extractAPIError(body []byte, fallback string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 {
		var m map[string]any
		if json.Unmarshal(trimmed, &m) == nil {
			for _, k := range []string{"error", "message", "detail"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v)
				}
			}
		}
		s := string(trimmed)
		if len(s) > 240 {
			s = s[:240] + "..."
		}
		return s
	}
	return fallback
}
