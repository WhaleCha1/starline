package svcpipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"starline/internal/svcproto"
)

// ErrUnsupportedPlatform is returned when native Windows Named Pipes are used on non-Windows OSes.
var ErrUnsupportedPlatform = errors.New("windows named pipes are not supported on this platform")

// PeerInfo describes the authenticated IPC caller reported by the underlying transport.
//
// Security note: on Windows without Authenticode code signing, ImagePath is obtained via
// QueryFullProcessImageName and serves as defense-in-depth logging / directory gating.
// It cannot defend against an attacker with write access to AllowedCallerDir or
// administrator/SYSTEM privileges. Full binary integrity requires Authenticode signature
// verification in a signed release.
type PeerInfo struct {
	PID       uint32 `json:"pid,omitempty"`
	ImagePath string `json:"image_path,omitempty"`
	Verified  bool   `json:"verified"`
	Reason    string `json:"reason,omitempty"`
}

// Conn represents a bidirectional IPC connection with optional caller metadata.
type Conn interface {
	net.Conn
	Peer() PeerInfo
}

// Listener accepts incoming IPC connections.
type Listener interface {
	Accept() (Conn, error)
	Close() error
	Addr() string
}

// Transport abstracts Named Pipe creation/dialing so servers and clients can be tested
// cross-platform without administrative privileges.
type Transport interface {
	Listen(addr string) (Listener, error)
	Dial(ctx context.Context, addr string) (net.Conn, error)
}

// HandlerFunc processes a validated, whitelisted IPC request.
type HandlerFunc func(ctx context.Context, req svcproto.Request, peer PeerInfo) svcproto.Response

// DefaultRequestTimeout bounds how long a single IPC request handler may run.
const DefaultRequestTimeout = 60 * time.Second

// maxUnauthEchoFrameBytes caps the read/write frame size when rejecting an unauthorized caller.
const maxUnauthEchoFrameBytes = 4 << 10

// ServerOptions configures an IPC Server.
type ServerOptions struct {
	PipeName         string
	AllowedUserSID   string // Interactive user SID recorded at install time (Windows SDDL)
	AllowedCallerDir string // Optional directory prefix restricting caller executable path
	Transport        Transport
	MaxFrameBytes    int
	RequestTimeout   time.Duration
	Logger           func(level, msg string)
	Handler          HandlerFunc
}

// Server serves JSON-line IPC requests over a Windows Named Pipe (or injected Transport).
type Server struct {
	opts     ServerOptions
	listener Listener

	mu          sync.Mutex
	closed      bool
	activeConns map[Conn]struct{}
	cancelAll   context.CancelFunc
}

// NewServer constructs a Server with safe defaults.
func NewServer(opts ServerOptions) (*Server, error) {
	if opts.PipeName == "" {
		opts.PipeName = svcproto.DefaultPipeName
	}
	if opts.MaxFrameBytes <= 0 {
		opts.MaxFrameBytes = svcproto.MaxFrameBytes
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = DefaultRequestTimeout
	}
	if opts.Handler == nil {
		return nil, errors.New("ipc server handler is required")
	}
	if opts.Transport == nil {
		opts.Transport = newDefaultTransport(opts.AllowedUserSID)
	}
	return &Server{
		opts:        opts,
		activeConns: make(map[Conn]struct{}),
	}, nil
}

// Listen binds the endpoint synchronously. Pass the listener to ServeListener
// or close it if startup is abandoned.
func (s *Server) Listen() (Listener, error) {
	return s.opts.Transport.Listen(s.opts.PipeName)
}

// Serve binds the listener and handles requests until ctx is canceled or Close is called.
func (s *Server) Serve(ctx context.Context) error {
	ln, err := s.Listen()
	if err != nil {
		return err
	}
	return s.ServeListener(ctx, ln)
}

// ServeListener serves requests on an already-bound Listener.
func (s *Server) ServeListener(ctx context.Context, ln Listener) error {
	serveCtx, serveCancel := context.WithCancel(ctx)
	defer serveCancel()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	s.listener = ln
	s.cancelAll = serveCancel
	s.mu.Unlock()

	go func() {
		<-serveCtx.Done()
		_ = s.Close()
	}()

	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		conn, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) || serveCtx.Err() != nil {
				return nil
			}
			s.logf("warn", "ipc accept error: %v", err)
			continue
		}
		if !s.trackConn(conn) {
			_ = conn.Close()
			return nil
		}
		wg.Add(1)
		go func(c Conn) {
			defer wg.Done()
			defer func() {
				s.untrackConn(c)
				_ = c.Close()
			}()
			s.handleConn(serveCtx, c)
		}(conn)
	}
}

func (s *Server) trackConn(c Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.activeConns == nil {
		s.activeConns = make(map[Conn]struct{})
	}
	s.activeConns[c] = struct{}{}
	return true
}

func (s *Server) untrackConn(c Conn) {
	s.mu.Lock()
	delete(s.activeConns, c)
	s.mu.Unlock()
}

// Close shuts down the underlying listener and all active connections immediately,
// canceling any in-flight request contexts.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.listener
	cancelAll := s.cancelAll
	s.cancelAll = nil
	conns := make([]Conn, 0, len(s.activeConns))
	for c := range s.activeConns {
		conns = append(conns, c)
	}
	s.activeConns = nil
	s.mu.Unlock()

	if cancelAll != nil {
		cancelAll()
	}
	var firstErr error
	if ln != nil {
		firstErr = ln.Close()
	}
	for _, c := range conns {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Addr returns the listening pipe address once Serve/ServeListener starts.
func (s *Server) Addr() string {
	s.mu.Lock()
	ln := s.listener
	s.mu.Unlock()
	if ln == nil {
		return s.opts.PipeName
	}
	return ln.Addr()
}

func (s *Server) handleConn(ctx context.Context, conn Conn) {
	br := bufio.NewReaderSize(conn, svcproto.FrameReadBufferSize)
	peer := conn.Peer()
	if err := ValidateCallerDir(peer, s.opts.AllowedCallerDir); err != nil {
		s.logf("warn", "ipc caller rejected pid=%d image=%q reason=%v", peer.PID, peer.ImagePath, err)
		echoLimit := s.opts.MaxFrameBytes
		if echoLimit > maxUnauthEchoFrameBytes {
			echoLimit = maxUnauthEchoFrameBytes
		}
		// Best-effort read of one capped request to echo its ID, then reject.
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		id := ""
		if line, rerr := svcproto.ReadFrameBuffered(br, echoLimit); rerr == nil {
			var req svcproto.Request
			if json.Unmarshal(line, &req) == nil {
				id = req.ID
			}
		}
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		errResp := svcproto.NewErrorResponse(id, svcproto.CodeAccessDenied, err.Error())
		if werr := svcproto.WriteFrameLimit(conn, errResp, echoLimit); errors.Is(werr, svcproto.ErrFrameTooLarge) {
			_ = svcproto.WriteFrameLimit(conn, svcproto.NewErrorResponse(id, svcproto.CodeAccessDenied, "caller is outside allowed directory"), echoLimit)
		}
		return
	}

	for {
		if ctx.Err() != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		raw, err := svcproto.ReadFrameBuffered(br, s.opts.MaxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return
			}
			if errors.Is(err, svcproto.ErrFrameTooLarge) {
				s.logf("warn", "ipc frame rejected pid=%d: %v", peer.PID, err)
				_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				_ = svcproto.WriteFrameLimit(conn, svcproto.NewErrorResponse("", svcproto.CodeFrameTooLarge, err.Error()), s.opts.MaxFrameBytes)
			}
			return
		}

		var req svcproto.Request
		if err := json.Unmarshal(raw, &req); err != nil {
			s.logf("warn", "ipc invalid json pid=%d", peer.PID)
			resp := svcproto.NewErrorResponse("", svcproto.CodeInvalidRequest, "invalid JSON request")
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = svcproto.WriteFrameLimit(conn, resp, s.opts.MaxFrameBytes)
			continue
		}

		if err := svcproto.ValidateRequest(req); err != nil {
			code := svcproto.CodeInvalidRequest
			if errors.Is(err, svcproto.ErrUnauthorizedMethod) {
				code = svcproto.CodeUnauthorizedMethod
			}
			s.logf("warn", "ipc rejected method=%q pid=%d image=%q code=%s", req.Method, peer.PID, peer.ImagePath, code)
			resp := svcproto.NewErrorResponse(req.ID, code, err.Error())
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = svcproto.WriteFrameLimit(conn, resp, s.opts.MaxFrameBytes)
			continue
		}

		reqCtx, reqCancel := context.WithTimeout(ctx, s.opts.RequestTimeout)
		stopWatch := watchConnDrop(ctx, conn, br, reqCancel)

		// Never log request YAML payload or response ephemeral secret!
		resp := s.opts.Handler(reqCtx, req, peer)
		stopWatch()
		reqCancel()

		if ctx.Err() != nil {
			return
		}
		if resp.ID == "" {
			resp.ID = req.ID
		}
		s.logf("info", "ipc method=%s pid=%d image=%q ok=%t code=%s", req.Method, peer.PID, peer.ImagePath, resp.OK, resp.Code)
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if err := svcproto.WriteFrameLimit(conn, resp, s.opts.MaxFrameBytes); err != nil {
			if errors.Is(err, svcproto.ErrFrameTooLarge) {
				_ = svcproto.WriteFrameLimit(conn, svcproto.NewErrorResponse(req.ID, svcproto.CodeFrameTooLarge, err.Error()), s.opts.MaxFrameBytes)
			}
			return
		}
	}
}

// watchConnDrop monitors br with non-destructive Peek(1) calls while a request handler
// runs so a disconnected peer cancels reqCtx instead of wedging handler locks.
func watchConnDrop(parentCtx context.Context, conn Conn, br *bufio.Reader, reqCancel context.CancelFunc) func() {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-done:
				return
			case <-parentCtx.Done():
				reqCancel()
				return
			default:
			}
			_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			_, err := br.Peek(1)
			if err == nil {
				// Client has queued bytes (pipelined request); leave them intact and stop watching.
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			// Any non-timeout error (EOF, broken pipe, ErrClosed) indicates caller disconnect.
			reqCancel()
			return
		}
	}()
	return func() {
		close(done)
		// Wake any blocked Peek immediately rather than waiting for the 200ms poll interval.
		_ = conn.SetReadDeadline(time.Now().Add(-time.Second))
		<-finished
		_ = conn.SetReadDeadline(time.Time{})
	}
}

func (s *Server) logf(level, format string, args ...any) {
	if s.opts.Logger != nil {
		s.opts.Logger(level, fmt.Sprintf(format, args...))
	}
}

// ValidateCallerDir verifies that peer.ImagePath resides directly inside or beneath
// allowedDir when allowedDir is non-empty.
//
// Security limitation (unsigned build): without Authenticode verification, this path
// check only deters casual calls from unrelated directories and cannot prevent
// impersonation by a process able to write to allowedDir.
func ValidateCallerDir(peer PeerInfo, allowedDir string) error {
	dir := strings.TrimSpace(allowedDir)
	if dir == "" {
		return nil
	}
	if strings.TrimSpace(peer.ImagePath) == "" {
		return errors.New("caller image path could not be determined")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve allowed caller dir: %w", err)
	}
	absCaller, err := filepath.Abs(peer.ImagePath)
	if err != nil {
		return fmt.Errorf("resolve caller image path: %w", err)
	}
	if evalDir, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = evalDir
	}
	if evalCaller, err := filepath.EvalSymlinks(absCaller); err == nil {
		absCaller = evalCaller
	}
	// Case-insensitive comparison on Windows paths; exact elsewhere.
	cleanDir := strings.ToLower(filepath.Clean(absDir))
	cleanCaller := strings.ToLower(filepath.Clean(absCaller))
	sep := string(filepath.Separator)
	if !strings.HasSuffix(cleanDir, sep) {
		cleanDir += sep
	}
	if !strings.HasPrefix(cleanCaller, cleanDir) {
		return fmt.Errorf("caller %q is outside allowed directory", peer.ImagePath)
	}
	return nil
}

// InMemoryTransport provides a privilege-free net.Pipe-backed Transport for unit tests.
type InMemoryTransport struct {
	Peer      PeerInfo
	mu        sync.Mutex
	listeners map[string]*inMemListener
}

// NewInMemoryTransport creates an in-memory IPC transport with optional synthetic peer metadata.
func NewInMemoryTransport(peer PeerInfo) *InMemoryTransport {
	return &InMemoryTransport{
		Peer:      peer,
		listeners: make(map[string]*inMemListener),
	}
}

func (t *InMemoryTransport) Listen(addr string) (Listener, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.listeners[addr]; exists {
		return nil, fmt.Errorf("address %q already in use", addr)
	}
	ln := &inMemListener{
		addr:   addr,
		ch:     make(chan Conn, 16),
		done:   make(chan struct{}),
		parent: t,
	}
	t.listeners[addr] = ln
	return ln, nil
}

func (t *InMemoryTransport) Dial(ctx context.Context, addr string) (net.Conn, error) {
	t.mu.Lock()
	ln, ok := t.listeners[addr]
	t.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("pipe %q not found", addr)
	}
	cSide, sSide := net.Pipe()
	select {
	case ln.ch <- &inMemConn{Conn: sSide, peer: t.Peer}:
		return cSide, nil
	case <-ln.done:
		_ = cSide.Close()
		_ = sSide.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		_ = cSide.Close()
		_ = sSide.Close()
		return nil, ctx.Err()
	}
}

type inMemListener struct {
	addr   string
	ch     chan Conn
	done   chan struct{}
	once   sync.Once
	parent *InMemoryTransport
}

func (l *inMemListener) Accept() (Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *inMemListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		l.parent.mu.Lock()
		delete(l.parent.listeners, l.addr)
		l.parent.mu.Unlock()
	})
	return nil
}

func (l *inMemListener) Addr() string {
	return l.addr
}

type inMemConn struct {
	net.Conn
	peer PeerInfo
}

func (c *inMemConn) Peer() PeerInfo {
	return c.peer
}
