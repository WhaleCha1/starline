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

func TestInMemoryPipeRoundTripAndGuards(t *testing.T) {
	allowedDir := t.TempDir()
	exePath := filepath.Join(allowedDir, "starline.exe")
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
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ctx)
	}()

	time.Sleep(30 * time.Millisecond)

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
	peer := PeerInfo{PID: 77, ImagePath: filepath.Join(other, "rogue.exe"), Verified: true}
	if err := ValidateCallerDir(peer, allowed); err == nil {
		t.Fatal("expected caller outside allowed dir to be rejected")
	}

	okPeer := PeerInfo{PID: 78, ImagePath: filepath.Join(allowed, "starline.exe"), Verified: true}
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
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
	}()

	time.Sleep(50 * time.Millisecond)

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
	tr := newDefaultTransport(sid)
	if ln2, err2 := tr.Listen(pipeName); err2 == nil {
		_ = ln2.Close()
		t.Fatal("expected second Listen on same pipe name to fail due to FILE_FLAG_FIRST_PIPE_INSTANCE")
	}

	_ = srv.Close()
	<-done
}
