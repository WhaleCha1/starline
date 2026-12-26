package svcpipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"starline/internal/svcproto"
)

func startInMemoryServer(t *testing.T, tr Transport, srv *Server) <-chan error {
	t.Helper()
	ln, err := tr.Listen(srv.opts.PipeName)
	if err != nil {
		t.Fatalf("Listen(%s): %v", srv.opts.PipeName, err)
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ServeListener(context.Background(), ln)
	}()
	return errCh
}

func callerFixture(t *testing.T, dir, name string) string {
	t.Helper()
	// EvalSymlinks expands Windows short names only when the file exists.
	// Model a real process image so both paths resolve on hosted runners.
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInMemoryPipeRoundTripAndGuards(t *testing.T) {
	allowedDir := t.TempDir()
	exePath := callerFixture(t, allowedDir, "starline.exe")
	tr := NewInMemoryTransport(PeerInfo{PID: 4242, ImagePath: exePath, Verified: true})

	var logs []string
	srv, err := NewServer(ServerOptions{
		PipeName:         "test-pipe",
		AllowedCallerDir: allowedDir,
		Transport:        tr,
		MaxFrameBytes:    4096,
		Logger: func(level, msg string) {
			logs = append(logs, level+":"+msg)
		},
		Handler: func(ctx context.Context, req svcproto.Request, peer PeerInfo) svcproto.Response {
			switch req.Method {
			case svcproto.MethodStatus:
				resp, _ := svcproto.NewOKResponse(req.ID, svcproto.StatusResult{
					Running:       true,
					State:         "running",
					PID:           999,
					ControllerURL: "http://127.0.0.1:19097",
					Secret:        "super-ephemeral-secret-do-not-log",
					TUNEnabled:    false,
				})
				return resp
			case svcproto.MethodSetTUN:
				var p svcproto.SetTUNParams
				if err := svcproto.DecodeStrict(req.Params, &p); err != nil {
					return svcproto.NewErrorResponse(req.ID, svcproto.CodeInvalidRequest, err.Error())
				}
				resp, _ := svcproto.NewOKResponse(req.ID, svcproto.StatusResult{
					Running:    true,
					State:      "running",
					TUNEnabled: p.Enabled,
				})
				return resp
			default:
				return svcproto.NewErrorResponse(req.ID, svcproto.CodeUnauthorizedMethod, "denied")
			}
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := startInMemoryServer(t, tr, srv)

	cli := NewClient(ClientOptions{
		PipeName:      "test-pipe",
		Transport:     tr,
		Timeout:       5 * time.Second,
		MaxFrameBytes: 4096,
	})

	st, err := cli.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Running || st.PID != 999 || st.Secret == "" {
		t.Fatalf("unexpected status: %+v", st)
	}

	tunRes, err := cli.SetTUN(ctx, true)
	if err != nil {
		t.Fatalf("SetTUN: %v", err)
	}
	if !tunRes.TUNEnabled {
		t.Fatal("expected TUNEnabled=true")
	}

	// Ensure unauthorized method is rejected client-side AND server-side.
	if err := cli.Call(ctx, "exec_shell", nil, nil); !errors.Is(err, svcproto.ErrUnauthorizedMethod) {
		t.Fatalf("expected ErrUnauthorizedMethod from client, got %v", err)
	}
	// Bypass client check by writing a raw frame directly to server.
	rawConn, err := tr.Dial(ctx, "test-pipe")
	if err != nil {
		t.Fatalf("raw Dial: %v", err)
	}
	if err := svcproto.WriteFrame(rawConn, svcproto.Request{ID: "evil-1", Method: "exec_shell"}); err != nil {
		_ = rawConn.Close()
		t.Fatalf("raw WriteFrame: %v", err)
	}
	line, err := svcproto.ReadFrame(rawConn, 4096)
	_ = rawConn.Close()
	if err != nil {
		t.Fatalf("raw ReadFrame: %v", err)
	}
	if !strings.Contains(string(line), svcproto.CodeUnauthorizedMethod) {
		t.Fatalf("expected server to reject unauthorized method, got %s", string(line))
	}

	// Oversized frame rejected. Write asynchronously because net.Pipe is unbuffered
	// and the server stops reading immediately once MaxFrameBytes is exceeded.
	bigConn, err := tr.Dial(ctx, "test-pipe")
	if err != nil {
		t.Fatalf("big Dial: %v", err)
	}
	go func() {
		_, _ = bigConn.Write([]byte(strings.Repeat("a", 5000) + "\n"))
	}()
	bigLine, _ := svcproto.ReadFrame(bigConn, 4096)
	_ = bigConn.Close()
	if !strings.Contains(string(bigLine), svcproto.CodeFrameTooLarge) {
		t.Fatalf("expected frame_too_large response, got %s", string(bigLine))
	}

	// Secret must NEVER appear in server logs.
	for _, entry := range logs {
		if strings.Contains(entry, "super-ephemeral-secret-do-not-log") {
			t.Fatalf("secret leaked in server log: %s", entry)
		}
	}

	_ = srv.Close()
	<-errCh
}

func TestCallerDirRejection(t *testing.T) {
	allowed := t.TempDir()
	other := t.TempDir()
	peer := PeerInfo{PID: 77, ImagePath: callerFixture(t, other, "rogue.exe"), Verified: true}
	if err := ValidateCallerDir(peer, allowed); err == nil {
		t.Fatal("expected caller outside allowed dir to be rejected")
	}

	okPeer := PeerInfo{PID: 78, ImagePath: callerFixture(t, allowed, "starline.exe"), Verified: true}
	if err := ValidateCallerDir(okPeer, allowed); err != nil {
		t.Fatalf("expected caller inside allowed dir to pass: %v", err)
	}
}

func TestWindowsNamedPipeLoopback(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows named pipe test runs only on Windows")
	}
	sid, err := CurrentProcessUserSID()
	if err != nil {
		t.Fatalf("CurrentProcessUserSID: %v", err)
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	pipeName := fmt.Sprintf(`\\.\pipe\starline-svc-test-%s`, hex.EncodeToString(rnd[:]))

	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	var capturedPeer PeerInfo
	srv, err := NewServer(ServerOptions{
		PipeName:         pipeName,
		AllowedUserSID:   sid,
		AllowedCallerDir: filepath.Dir(exePath),
		Handler: func(ctx context.Context, req svcproto.Request, peer PeerInfo) svcproto.Response {
			capturedPeer = peer
			resp, _ := svcproto.NewOKResponse(req.ID, svcproto.StatusResult{
				Running: false,
				State:   "stopped",
			})
			return resp
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := newDefaultTransport(sid)
	ln, err := tr.Listen(pipeName)
	if err != nil {
		t.Fatalf("Listen(%s): %v", pipeName, err)
	}
	done := make(chan error, 1)
	go func() {
		done <- srv.ServeListener(ctx, ln)
	}()

	cli := NewClient(ClientOptions{
		PipeName: pipeName,
		Timeout:  5 * time.Second,
	})
	st, err := cli.Status(ctx)
	if err != nil {
		_ = srv.Close()
		t.Fatalf("named pipe Status: %v", err)
	}
	if st.State != "stopped" {
		t.Fatalf("unexpected state %q", st.State)
	}
	if capturedPeer.PID != uint32(os.Getpid()) {
		t.Fatalf("expected peer PID %d, got %d", os.Getpid(), capturedPeer.PID)
	}
	if capturedPeer.ImagePath == "" {
		t.Fatal("expected peer ImagePath to be populated")
	}

	// Verify FILE_FLAG_FIRST_PIPE_INSTANCE blocks squatting on the same pipe name.
	if ln2, err2 := tr.Listen(pipeName); err2 == nil {
		_ = ln2.Close()
		t.Fatal("expected second Listen on same pipe name to fail due to FILE_FLAG_FIRST_PIPE_INSTANCE")
	}

	_ = srv.Close()
	<-done
}

func TestServerCloseTerminatesActiveConnAndCancelsReqCtx(t *testing.T) {
	tr := NewInMemoryTransport(PeerInfo{PID: 1001, ImagePath: `C:\Starline\starline.exe`, Verified: true})
	started := make(chan struct{})
	ctxDone := make(chan error, 1)

	srv, err := NewServer(ServerOptions{
		PipeName:  "close-cancel-pipe",
		Transport: tr,
		Handler: func(ctx context.Context, req svcproto.Request, _ PeerInfo) svcproto.Response {
			close(started)
			<-ctx.Done()
			ctxDone <- ctx.Err()
			return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, ctx.Err().Error())
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	serveDone := startInMemoryServer(t, tr, srv)

	cliConn, err := tr.Dial(context.Background(), "close-cancel-pipe")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = cliConn.Close() }()

	if err := svcproto.WriteFrame(cliConn, svcproto.Request{ID: "slow-1", Method: svcproto.MethodStatus}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("Server.Close: %v", err)
	}
	select {
	case cerr := <-ctxDone:
		if !errors.Is(cerr, context.Canceled) {
			t.Fatalf("expected context.Canceled on Server.Close, got %v", cerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler reqCtx was not canceled promptly on Server.Close")
	}
	select {
	case <-serveDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit promptly after Server.Close")
	}
}

func TestServerCancelsReqCtxOnClientDisconnect(t *testing.T) {
	tr := NewInMemoryTransport(PeerInfo{PID: 1002, ImagePath: `C:\Starline\starline.exe`, Verified: true})
	started := make(chan struct{})
	ctxDone := make(chan error, 1)

	srv, err := NewServer(ServerOptions{
		PipeName:       "drop-cancel-pipe",
		Transport:      tr,
		RequestTimeout: 30 * time.Second,
		Handler: func(ctx context.Context, req svcproto.Request, _ PeerInfo) svcproto.Response {
			close(started)
			<-ctx.Done()
			ctxDone <- ctx.Err()
			return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, ctx.Err().Error())
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	serveDone := startInMemoryServer(t, tr, srv)

	cliConn, err := tr.Dial(context.Background(), "drop-cancel-pipe")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	if err := svcproto.WriteFrame(cliConn, svcproto.Request{ID: "drop-1", Method: svcproto.MethodStatus}); err != nil {
		_ = cliConn.Close()
		t.Fatalf("WriteFrame: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		_ = cliConn.Close()
		t.Fatal("handler did not start")
	}
	_ = cliConn.Close()

	select {
	case cerr := <-ctxDone:
		if !errors.Is(cerr, context.Canceled) {
			t.Fatalf("expected context.Canceled on client disconnect, got %v", cerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler reqCtx was not canceled promptly on client disconnect")
	}

	_ = srv.Close()
	<-serveDone
}

func TestServerRequestTimeoutCancelsHandler(t *testing.T) {
	tr := NewInMemoryTransport(PeerInfo{PID: 1003, ImagePath: `C:\Starline\starline.exe`, Verified: true})
	ctxDone := make(chan error, 1)

	srv, err := NewServer(ServerOptions{
		PipeName:       "timeout-pipe",
		Transport:      tr,
		RequestTimeout: 80 * time.Millisecond,
		Handler: func(ctx context.Context, req svcproto.Request, _ PeerInfo) svcproto.Response {
			<-ctx.Done()
			ctxDone <- ctx.Err()
			return svcproto.NewErrorResponse(req.ID, svcproto.CodeInternal, ctx.Err().Error())
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	serveDone := startInMemoryServer(t, tr, srv)

	cli := NewClient(ClientOptions{PipeName: "timeout-pipe", Transport: tr, Timeout: 2 * time.Second})
	if _, err := cli.Status(context.Background()); err == nil {
		t.Fatal("expected timeout error response")
	}
	select {
	case cerr := <-ctxDone:
		if !errors.Is(cerr, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", cerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected handler context deadline exceeded")
	}

	_ = srv.Close()
	<-serveDone
}

func TestServerUnauthEchoFrameCappedAt4KiB(t *testing.T) {
	allowedDir := t.TempDir()
	rogueDir := t.TempDir()
	tr := NewInMemoryTransport(PeerInfo{
		PID:       2001,
		ImagePath: callerFixture(t, rogueDir, "rogue.exe"),
		Verified:  true,
	})

	srv, err := NewServer(ServerOptions{
		PipeName:         "unauth-cap-pipe",
		AllowedCallerDir: allowedDir,
		MaxFrameBytes:    64 << 10,
		Transport:        tr,
		Handler: func(_ context.Context, req svcproto.Request, _ PeerInfo) svcproto.Response {
			t.Fatalf("unauthenticated caller must never reach handler: %+v", req)
			return svcproto.Response{}
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	serveDone := startInMemoryServer(t, tr, srv)

	cliConn, err := tr.Dial(context.Background(), "unauth-cap-pipe")
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = cliConn.Close() }()

	// Write asynchronously because net.Pipe is unbuffered and the server stops reading at 4 KiB.
	bigReq := `{"id":"big-id","method":"status","pad":"` + strings.Repeat("x", 10*1024) + `"}` + "\n"
	go func() {
		_, _ = cliConn.Write([]byte(bigReq))
	}()

	line, err := svcproto.ReadFrame(cliConn, maxUnauthEchoFrameBytes)
	if err != nil {
		t.Fatalf("expected bounded rejection response <= %d bytes, got err=%v", maxUnauthEchoFrameBytes, err)
	}
	if !strings.Contains(string(line), svcproto.CodeAccessDenied) {
		t.Fatalf("expected access_denied response, got %s", string(line))
	}
	if strings.Contains(string(line), `"id":"big-id"`) {
		t.Fatalf("oversized unauth frame ID must not be echoed: %s", string(line))
	}

	_ = srv.Close()
	<-serveDone
}
