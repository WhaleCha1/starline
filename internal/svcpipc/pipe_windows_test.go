//go:build windows

package svcpipc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"starline/internal/svcproto"
)

func testUniquePipeName(t *testing.T) string {
	t.Helper()
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return fmt.Sprintf(`\\.\pipe\starline-svc-pipe-test-%s`, hex.EncodeToString(rnd[:]))
}

func TestWinPipeListenerCloseEvCleanup(t *testing.T) {
	sid, err := CurrentProcessUserSID()
	if err != nil {
		t.Fatalf("CurrentProcessUserSID: %v", err)
	}
	tr := newDefaultTransport(sid)

	// Case 1: Close without ever calling Accept must close closeEv immediately.
	ln1, err := tr.Listen(testUniquePipeName(t))
	if err != nil {
		t.Fatalf("Listen 1: %v", err)
	}
	wl1 := ln1.(*winPipeListener)
	wl1.mu.Lock()
	ev1 := wl1.closeEv
	wl1.mu.Unlock()
	if ev1 == 0 {
		t.Fatal("expected non-zero closeEv after Listen")
	}
	if err := wl1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := wl1.Close(); err != nil {
		t.Fatalf("double Close 1: %v", err)
	}
	wl1.mu.Lock()
	after1 := wl1.closeEv
	wl1.mu.Unlock()
	if after1 != 0 {
		t.Fatalf("expected closeEv cleared after Close without Accept, got %v", after1)
	}

	// Case 2: Close while Accept is waiting must close closeEv after Accept exits.
	ln2, err := tr.Listen(testUniquePipeName(t))
	if err != nil {
		t.Fatalf("Listen 2: %v", err)
	}
	wl2 := ln2.(*winPipeListener)
	acceptErrCh := make(chan error, 1)
	go func() {
		_, aerr := wl2.Accept()
		acceptErrCh <- aerr
	}()

	time.Sleep(30 * time.Millisecond)
	if err := wl2.Close(); err != nil {
		t.Fatalf("Close 2: %v", err)
	}
	select {
	case aerr := <-acceptErrCh:
		if !errors.Is(aerr, net.ErrClosed) {
			t.Fatalf("expected net.ErrClosed from Accept, got %v", aerr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Accept did not exit after Close")
	}
	wl2.mu.Lock()
	after2 := wl2.closeEv
	active2 := wl2.activeAccepts
	wl2.mu.Unlock()
	if after2 != 0 || active2 != 0 {
		t.Fatalf("expected closeEv=0 and activeAccepts=0 after Accept exit, got closeEv=%v activeAccepts=%d", after2, active2)
	}
}

func TestWinPipeConnReusesEventsAndLargeFrame(t *testing.T) {
	sid, err := CurrentProcessUserSID()
	if err != nil {
		t.Fatalf("CurrentProcessUserSID: %v", err)
	}
	pipeName := testUniquePipeName(t)
	tr := newDefaultTransport(sid)
	ln, err := tr.Listen(pipeName)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	srvConnCh := make(chan Conn, 1)
	srvErrCh := make(chan error, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr != nil {
			srvErrCh <- aerr
			return
		}
		srvConnCh <- c
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cliConn, err := tr.Dial(ctx, pipeName)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = cliConn.Close() }()

	var srvConn Conn
	select {
	case srvConn = <-srvConnCh:
	case aerr := <-srvErrCh:
		t.Fatalf("Accept: %v", aerr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for Accept")
	}
	defer func() { _ = srvConn.Close() }()

	cliPipe := cliConn.(*winPipeConn)
	srvPipe := srvConn.(*winPipeConn)

	// Echo goroutine reading buffered frames and writing them back.
	srvDone := make(chan error, 1)
	go func() {
		br := bufio.NewReaderSize(srvConn, svcproto.FrameReadBufferSize)
		for i := 0; i < 3; i++ {
			line, rerr := svcproto.ReadFrameBuffered(br, svcproto.MaxFrameBytes)
			if rerr != nil {
				srvDone <- rerr
				return
			}
			line = append(line, '\n')
			if _, werr := srvConn.Write(line); werr != nil {
				srvDone <- werr
				return
			}
		}
		srvDone <- nil
	}()

	br := bufio.NewReaderSize(cliConn, svcproto.FrameReadBufferSize)
	payloads := []string{
		`{"msg":"one"}`,
		`{"msg":"two"}`,
		`{"msg":"` + strings.Repeat("z", 550*1024) + `"}`,
	}

	var firstReadEv, firstWriteEv windows.Handle
	for i, p := range payloads {
		if _, err := cliConn.Write([]byte(p + "\n")); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		got, err := svcproto.ReadFrameBuffered(br, svcproto.MaxFrameBytes)
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if !bytes.Equal(got, []byte(p)) {
			t.Fatalf("round-trip mismatch on frame %d: got len=%d want len=%d", i, len(got), len(p))
		}

		cliPipe.readMu.Lock()
		rEv := cliPipe.readEv
		cliPipe.readMu.Unlock()
		cliPipe.writeMu.Lock()
		wEv := cliPipe.writeEv
		cliPipe.writeMu.Unlock()

		if rEv == 0 || wEv == 0 {
			t.Fatalf("expected non-zero reusable events on frame %d, got readEv=%v writeEv=%v", i, rEv, wEv)
		}
		if i == 0 {
			firstReadEv = rEv
			firstWriteEv = wEv
		} else if rEv != firstReadEv || wEv != firstWriteEv {
			t.Fatalf("expected event handles reused on frame %d: got (%v,%v) want (%v,%v)", i, rEv, wEv, firstReadEv, firstWriteEv)
		}
	}

	if err := <-srvDone; err != nil {
		t.Fatalf("server echo error: %v", err)
	}

	if err := cliConn.Close(); err != nil {
		t.Fatalf("cli Close: %v", err)
	}
	if err := cliConn.Close(); err != nil {
		t.Fatalf("cli double Close: %v", err)
	}
	cliPipe.readMu.Lock()
	closedReadEv := cliPipe.readEv
	cliPipe.readMu.Unlock()
	cliPipe.writeMu.Lock()
	closedWriteEv := cliPipe.writeEv
	cliPipe.writeMu.Unlock()
	if closedReadEv != 0 || closedWriteEv != 0 {
		t.Fatalf("expected client events cleared on Close, got readEv=%v writeEv=%v", closedReadEv, closedWriteEv)
	}

	if err := srvConn.Close(); err != nil {
		t.Fatalf("srv Close: %v", err)
	}
	srvPipe.readMu.Lock()
	srvReadEv := srvPipe.readEv
	srvPipe.readMu.Unlock()
	srvPipe.writeMu.Lock()
	srvWriteEv := srvPipe.writeEv
	srvPipe.writeMu.Unlock()
	if srvReadEv != 0 || srvWriteEv != 0 {
		t.Fatalf("expected server events cleared on Close, got readEv=%v writeEv=%v", srvReadEv, srvWriteEv)
	}
}

func TestWinPipeListenerPrecreatesNextInstance(t *testing.T) {
	sid, err := CurrentProcessUserSID()
	if err != nil {
		t.Fatalf("CurrentProcessUserSID: %v", err)
	}
	pipeName := testUniquePipeName(t)
	tr := newDefaultTransport(sid)
	ln, err := tr.Listen(pipeName)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	wl := ln.(*winPipeListener)

	srv1Ch := make(chan Conn, 1)
	srv1ErrCh := make(chan error, 1)
	go func() {
		c, aerr := ln.Accept()
		if aerr != nil {
			srv1ErrCh <- aerr
			return
		}
		srv1Ch <- c
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli1, err := tr.Dial(ctx, pipeName)
	if err != nil {
		t.Fatalf("Dial 1: %v", err)
	}
	defer func() { _ = cli1.Close() }()

	var srv1 Conn
	select {
	case srv1 = <-srv1Ch:
	case aerr := <-srv1ErrCh:
		t.Fatalf("Accept 1: %v", aerr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for Accept 1")
	}
	defer func() { _ = srv1.Close() }()

	// Without calling Accept() a second time, a standby listening instance must already exist.
	wl.mu.Lock()
	standby := wl.first
	wl.mu.Unlock()
	if standby == 0 {
		_, cerr := createNamedPipeInstance(pipeName, wl.sa, false)
		t.Fatalf("expected pre-created standby pipe instance after Accept 1 returned (createNamedPipeInstance err=%v)", cerr)
	}

	// Second client must connect immediately without hitting ERROR_FILE_NOT_FOUND.
	cli2, err := tr.Dial(ctx, pipeName)
	if err != nil {
		t.Fatalf("Dial 2 failed during zero-Accept gap: %v", err)
	}
	defer func() { _ = cli2.Close() }()

	srv2, err := ln.Accept()
	if err != nil {
		t.Fatalf("Accept 2: %v", err)
	}
	defer func() { _ = srv2.Close() }()

	if _, err := cli2.Write([]byte("ping\n")); err != nil {
		t.Fatalf("cli2 write: %v", err)
	}
	buf := make([]byte, 16)
	n, err := srv2.Read(buf)
	if err != nil || string(buf[:n]) != "ping\n" {
		t.Fatalf("srv2 read got %q err=%v", string(buf[:n]), err)
	}
}

func TestWinPipeBuildPipeSDDL(t *testing.T) {
	sid, err := CurrentProcessUserSID()
	if err != nil {
		t.Fatalf("CurrentProcessUserSID: %v", err)
	}
	sddl, err := BuildPipeSDDL(sid)
	if err != nil {
		t.Fatalf("BuildPipeSDDL: %v", err)
	}
	wantStrict := fmt.Sprintf("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x0012019b;;;%s)", sid)
	if sddl != wantStrict {
		t.Fatalf("strict SDDL=%q want=%q", sddl, wantStrict)
	}
	if strings.Contains(sddl, "GRGW") {
		t.Fatalf("strict SDDL must not grant GRGW/FILE_CREATE_PIPE_INSTANCE: %q", sddl)
	}
	sddlNonElev, err := BuildPipeSDDLForMode(sid, false)
	if err != nil {
		t.Fatalf("BuildPipeSDDLForMode(false): %v", err)
	}
	wantNonElev := fmt.Sprintf("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;%s)", sid)
	if sddlNonElev != wantNonElev {
		t.Fatalf("non-elevated SDDL=%q want=%q", sddlNonElev, wantNonElev)
	}
	if _, err := BuildPipeSDDL("not-a-sid"); err == nil {
		t.Fatal("expected invalid SID to be rejected")
	}
}
