package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"starline/internal/redact"
	"starline/internal/store"
)

const (
	csrfHeaderName      = "X-Starline-CSRF"
	sessionCookieName   = "starline_sid"
	csrfDomainSeparator = "starline:csrf:v1"
	defaultAppCSP       = "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; img-src 'self' data: blob:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; connect-src 'self'"
	devOriginLocalhost  = "http://localhost:5173"
	devOriginLoopback   = "http://127.0.0.1:5173"
)

// randRead is swappable in unit tests to verify fail-closed behavior on CSPRNG errors.
var randRead = rand.Read

type authKind string

const (
	authNone   authKind = ""
	authBearer authKind = "cli"
	authCookie authKind = "ui"
)

type authContextKey struct{}

// NewHTTPServer builds an http.Server configured safely for SSE streaming:
// ReadHeaderTimeout=10s, IdleTimeout=60s, and deliberately NO WriteTimeout.
func NewHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func generateRandomHex(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := randRead(b); err != nil {
		// Fail closed: never degrade tokens or trace IDs to predictable timestamps.
		panic(fmt.Sprintf("starline: crypto/rand.Read failed: %v", err))
	}
	return hex.EncodeToString(b)
}

func generateCSRFToken() string {
	return generateRandomHex(32)
}

func generateAuthToken() string {
	return generateRandomHex(32)
}

func newTraceID() string {
	return generateRandomHex(8)
}

// isAllowedHost strictly requires loopback Host values (127.0.0.0/8, ::1, or localhost) with a valid port.
func isAllowedHost(rawHost string) bool {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return false
	}
	host, portStr, err := net.SplitHostPort(h)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return false
	}
	hostLower := strings.ToLower(host)
	if hostLower == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" || addr.Is4In6() || !addr.IsLoopback() {
		return false
	}
	return true
}

func isDevCORSOrigin(origin string) bool {
	return origin == devOriginLocalhost || origin == devOriginLoopback
}

func (s *Server) isAllowedOrigin(origin, reqHost string) bool {
	if s.allowDevCORS && isDevCORSOrigin(origin) {
		return true
	}
	return isAllowedHost(reqHost) && (origin == "http://"+reqHost)
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isAllowedMutatingContentType(method, urlPath, mediaType string) bool {
	if method == http.MethodPost && urlPath == "/api/kernel/install" && strings.EqualFold(mediaType, "application/zip") {
		return true
	}
	if strings.EqualFold(mediaType, "application/json") {
		return true
	}
	if method == http.MethodPut && urlPath == "/api/theme/custom.css" {
		return strings.EqualFold(mediaType, "text/css") || strings.EqualFold(mediaType, "text/plain")
	}
	if method == http.MethodPost && urlPath == "/api/theme/assets" {
		return strings.EqualFold(mediaType, "multipart/form-data")
	}
	return false
}

func allowedMutatingContentTypeMsg(method, urlPath string) string {
	if method == http.MethodPost && urlPath == "/api/kernel/install" {
		return "Content-Type must be application/json or application/zip"
	}
	if method == http.MethodPut && urlPath == "/api/theme/custom.css" {
		return "Content-Type must be application/json, text/css, or text/plain"
	}
	if method == http.MethodPost && urlPath == "/api/theme/assets" {
		return "Content-Type must be application/json or multipart/form-data"
	}
	return "Content-Type must be application/json"
}

func (s *Server) hasAuthorizationHeader(r *http.Request) bool {
	return strings.TrimSpace(r.Header.Get("Authorization")) != ""
}

func (s *Server) authenticateBearer(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		return false
	}
	scheme, token, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	token = strings.TrimSpace(token)
	if len(token) == 0 || len(s.authToken) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.authToken)) == 1
}

func (s *Server) authenticateCookie(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	val := strings.TrimSpace(c.Value)
	if len(val) == 0 || len(s.csrfToken) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(val), []byte(s.csrfToken)) == 1
}

func deriveCSRFToken(sessionSecret string) string {
	mac := hmac.New(sha256.New, []byte(sessionSecret))
	mac.Write([]byte(csrfDomainSeparator))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) csrfHeaderValue() string {
	if len(s.csrfToken) == 0 {
		return ""
	}
	return deriveCSRFToken(s.csrfToken)
}

func (s *Server) verifyCSRFHeader(r *http.Request) bool {
	provided := strings.TrimSpace(r.Header.Get(csrfHeaderName))
	expected := s.csrfHeaderValue()
	if len(provided) == 0 || len(expected) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func (s *Server) setSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    s.csrfToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

func authKindFromRequest(r *http.Request) authKind {
	if v, ok := r.Context().Value(authContextKey{}).(authKind); ok {
		return v
	}
	return authNone
}

func (s *Server) withSecurity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", defaultAppCSP)

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if s.allowDevCORS && isDevCORSOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, "+csrfHeaderName)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}

		if r.Method == http.MethodOptions {
			if !isAllowedHost(r.Host) {
				writeError(w, http.StatusForbidden, "invalid Host header; only 127.0.0.1:<port> or localhost:<port> allowed")
				return
			}
			if origin != "" && !s.isAllowedOrigin(origin, r.Host) {
				writeError(w, http.StatusForbidden, "origin not allowed")
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		isAPI := r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/")
		if isAPI {
			if !isAllowedHost(r.Host) {
				writeError(w, http.StatusForbidden, "invalid Host header; only 127.0.0.1:<port> or localhost:<port> allowed")
				return
			}
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				writeError(w, http.StatusForbidden, "cross-site request rejected")
				return
			}
			if origin != "" && !s.isAllowedOrigin(origin, r.Host) {
				writeError(w, http.StatusForbidden, "origin not allowed")
				return
			}

			isHealthProbe := r.URL.Path == "/api/health" && r.Method == http.MethodGet
			kind := authNone
			if s.authenticateBearer(r) {
				kind = authBearer
			} else if s.hasAuthorizationHeader(r) && !isHealthProbe {
				writeError(w, http.StatusUnauthorized, "invalid authorization credentials")
				return
			} else if s.authenticateCookie(r) {
				kind = authCookie
			}

			if isHealthProbe {
				ctx := context.WithValue(r.Context(), authContextKey{}, kind)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			if kind == authNone {
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}

			if isMutatingMethod(r.Method) {
				if kind == authCookie && !s.verifyCSRFHeader(r) {
					writeError(w, http.StatusForbidden, "missing or invalid CSRF token")
					return
				}

				// Enforce Content-Type: application/json for mutating requests, except the
				// theme endpoints that also accept plain CSS or multipart asset uploads.
				hasBody := r.ContentLength > 0 || len(r.TransferEncoding) > 0
				if r.Method != http.MethodDelete || hasBody {
					ct := strings.TrimSpace(r.Header.Get("Content-Type"))
					mediaType, _, err := mime.ParseMediaType(ct)
					if err != nil || !isAllowedMutatingContentType(r.Method, r.URL.Path, mediaType) {
						writeError(w, http.StatusUnsupportedMediaType, allowedMutatingContentTypeMsg(r.Method, r.URL.Path))
						return
					}
				}
			}

			ctx := context.WithValue(r.Context(), authContextKey{}, kind)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		if isMutatingMethod(r.Method) {
			if !isAllowedHost(r.Host) {
				writeError(w, http.StatusForbidden, "invalid Host header; only 127.0.0.1:<port> or localhost:<port> allowed")
				return
			}
			if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				writeError(w, http.StatusForbidden, "cross-site request rejected")
				return
			}
			if origin != "" && !s.isAllowedOrigin(origin, r.Host) {
				writeError(w, http.StatusForbidden, "origin not allowed")
				return
			}
			if !s.authenticateBearer(r) && !(s.authenticateCookie(r) && s.verifyCSRFHeader(r)) {
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	if authKindFromRequest(r) == authNone {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, SessionResponse{CSRFToken: s.csrfHeaderValue()})
}

func actorFromRequest(r *http.Request) string {
	switch authKindFromRequest(r) {
	case authBearer:
		return "cli"
	case authCookie:
		return "ui"
	default:
		return "unknown"
	}
}

func (s *Server) writeAudit(ctx context.Context, r *http.Request, action, target string, before, after any, result string, started time.Time, errMsg string) int64 {
	if s.store == nil {
		return 0
	}
	beforeJSON := ""
	if before != nil {
		if b, err := json.Marshal(before); err == nil {
			beforeJSON = redact.Text(string(b))
		}
	}
	afterJSON := ""
	if after != nil {
		if b, err := json.Marshal(after); err == nil {
			afterJSON = redact.Text(string(b))
		}
	}
	elapsed := time.Since(started).Milliseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	traceID := newTraceID()
	rec := store.ControlAuditRecord{
		TS:         time.Now().UTC(),
		TraceID:    traceID,
		Actor:      actorFromRequest(r),
		Action:     action,
		Target:     redact.Text(target),
		BeforeJSON: beforeJSON,
		AfterJSON:  afterJSON,
		Result:     result,
		ElapsedMS:  elapsed,
		ErrorMsg:   redact.Text(errMsg),
	}
	id, err := s.store.InsertControlAudit(ctx, rec)
	if s.logs != nil {
		lvl := "info"
		if result == "err" {
			lvl = "warn"
		}
		msg := fmt.Sprintf("audit action=%s target=%s result=%s elapsed_ms=%d", action, redact.Text(target), result, elapsed)
		if errMsg != "" {
			msg += " err=" + redact.Text(errMsg)
		}
		s.logs.Emit("audit", lvl, msg)
	}
	if err != nil {
		return 0
	}
	return id
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any, disallowUnknown bool) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	if err != nil {
		return err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}
