//go:build windows

package svcpipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipeRejectRemoteClients = 0x00000008
	pipeBufferSize          = 64 * 1024
	errorPipeConnected      = windows.ERROR_PIPE_CONNECTED
	errorPipeBusy           = windows.ERROR_PIPE_BUSY
	errorNoData             = windows.ERROR_NO_DATA
	errorBrokenPipe         = windows.ERROR_BROKEN_PIPE
	errorOperationAborted   = windows.ERROR_OPERATION_ABORTED
	errorIOPending          = windows.ERROR_IO_PENDING
	errorMoreData           = windows.ERROR_MORE_DATA
)

var (
	modKernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeClientProcessId = modKernel32.NewProc("GetNamedPipeClientProcessId")
	procWaitNamedPipeW              = modKernel32.NewProc("WaitNamedPipeW")
)

type windowsPipeTransport struct {
	allowedUserSID string
}

func newDefaultTransport(allowedUserSID string) Transport {
	return &windowsPipeTransport{allowedUserSID: allowedUserSID}
}

// pipeClientOnlyMask grants FILE_GENERIC_READ | (FILE_GENERIC_WRITE & ~FILE_CREATE_PIPE_INSTANCE),
// allowing CreateFile(GENERIC_READ|GENERIC_WRITE) while preventing extra CreateNamedPipe instances.
const pipeClientOnlyMask = "0x0012019b"

// BuildPipeSDDL constructs the strict service-mode protected DACL granting full access to
// SYSTEM (SY) and BUILTIN\Administrators (BA), and client-only read/write rights without
// FILE_CREATE_PIPE_INSTANCE (0x0004) to allowedUserSID.
func BuildPipeSDDL(allowedUserSID string) (string, error) {
	return BuildPipeSDDLForMode(allowedUserSID, true)
}

// BuildPipeSDDLForMode constructs the protected Named Pipe DACL. When systemMode is true
// (used by NT AUTHORITY\SYSTEM and elevated Administrators), allowedUserSID receives
// 0x0012019b (no FILE_CREATE_PIPE_INSTANCE). Non-elevated listeners matching allowedUserSID
// set systemMode=false so subsequent CreateNamedPipe instances can be created under the same token.
func BuildPipeSDDLForMode(allowedUserSID string, systemMode bool) (string, error) {
	sddl := "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
	if allowedUserSID != "" {
		sid, err := windows.StringToSid(allowedUserSID)
		if err != nil {
			return "", fmt.Errorf("invalid allowed user SID %q: %w", allowedUserSID, err)
		}
		rights := pipeClientOnlyMask
		if !systemMode {
			rights = "GRGW"
		}
		sddl += fmt.Sprintf("(A;;%s;;;%s)", rights, sid.String())
	}
	return sddl, nil
}

func isCurrentProcessPrivileged() bool {
	token := windows.GetCurrentProcessToken()
	if tu, err := token.GetTokenUser(); err == nil && tu.User.Sid != nil {
		if tu.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
			return true
		}
	}
	if !token.IsElevated() {
		return false
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return false
	}
	for _, g := range groups.AllGroups() {
		if g.Sid != nil &&
			g.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) &&
			g.Attributes&windows.SE_GROUP_ENABLED != 0 {
			return true
		}
	}
	return false
}

// CurrentProcessUserSID returns the SID string of the current process token user.
func CurrentProcessUserSID() (string, error) {
	token := windows.GetCurrentProcessToken()
	tu, err := token.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("GetTokenUser: %w", err)
	}
	return tu.User.Sid.String(), nil
}

func (t *windowsPipeTransport) Listen(addr string) (Listener, error) {
	systemMode := isCurrentProcessPrivileged()
	sddl, err := BuildPipeSDDLForMode(t.allowedUserSID, systemMode)
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("SecurityDescriptorFromString: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}

	// Create the very first instance with FILE_FLAG_FIRST_PIPE_INSTANCE to prevent
	// pipe squatting by another process that pre-created the same pipe name.
	first, err := createNamedPipeInstance(addr, sa, true)
	if err != nil {
		return nil, err
	}
	closeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(first)
		return nil, fmt.Errorf("CreateEvent: %w", err)
	}
	return &winPipeListener{
		addr:    addr,
		sa:      sa,
		first:   first,
		closeEv: closeEv,
	}, nil
}

func createNamedPipeInstance(addr string, sa *windows.SecurityAttributes, isFirst bool) (windows.Handle, error) {
	pName, err := windows.UTF16PtrFromString(addr)
	if err != nil {
		return 0, fmt.Errorf("UTF16PtrFromString(%q): %w", addr, err)
	}
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if isFirst {
		openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | pipeRejectRemoteClients)
	h, err := windows.CreateNamedPipe(
		pName,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		pipeBufferSize,
		pipeBufferSize,
		0,
		sa,
	)
	if err != nil {
		return 0, fmt.Errorf("CreateNamedPipe(%q): %w", addr, err)
	}
	return h, nil
}

func (t *windowsPipeTransport) Dial(ctx context.Context, addr string) (net.Conn, error) {
	pName, err := windows.UTF16PtrFromString(addr)
	if err != nil {
		return nil, fmt.Errorf("UTF16PtrFromString(%q): %w", addr, err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			pName,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err == nil {
			return newWinPipeConn(h, addr, PeerInfo{}), nil
		}
		if !errors.Is(err, errorPipeBusy) {
			return nil, fmt.Errorf("open pipe %q: %w", addr, err)
		}
		waitMs := uint32(250)
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl)
			if rem <= 0 {
				return nil, context.DeadlineExceeded
			}
			if rem < 250*time.Millisecond {
				waitMs = uint32(rem.Milliseconds())
				if waitMs == 0 {
					waitMs = 1
				}
			}
		}
		r1, _, callErr := procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pName)), uintptr(waitMs))
		if r1 == 0 {
			if errors.Is(callErr, syscall.Errno(windows.ERROR_SEM_TIMEOUT)) {
				continue
			}
			return nil, fmt.Errorf("WaitNamedPipe(%q): %w", addr, callErr)
		}
	}
}

type winPipeListener struct {
	addr string
	sa   *windows.SecurityAttributes

	mu            sync.Mutex
	first         windows.Handle
	closeEv       windows.Handle
	closed        bool
	activeAccepts int
}

func (l *winPipeListener) releaseCloseEvLocked() windows.Handle {
	if !l.closed || l.activeAccepts != 0 || l.closeEv == 0 {
		return 0
	}
	ev := l.closeEv
	l.closeEv = 0
	return ev
}

func (l *winPipeListener) Addr() string {
	return l.addr
}

func (l *winPipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	first := l.first
	l.first = 0
	closeEv := l.closeEv
	evToClose := l.releaseCloseEvLocked()
	l.mu.Unlock()

	if closeEv != 0 && evToClose == 0 {
		_ = windows.SetEvent(closeEv)
	}
	if first != 0 {
		_ = windows.CloseHandle(first)
	}
	if evToClose != 0 {
		_ = windows.CloseHandle(evToClose)
	}
	return nil
}

func (l *winPipeListener) ensureNextInstance() {
	l.mu.Lock()
	if l.closed || l.first != 0 {
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()

	next, err := createNamedPipeInstance(l.addr, l.sa, false)
	if err != nil {
		return
	}
	l.mu.Lock()
	if l.closed || l.first != 0 {
		l.mu.Unlock()
		_ = windows.CloseHandle(next)
		return
	}
	l.first = next
	l.mu.Unlock()
}

func (l *winPipeListener) Accept() (Conn, error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}
	closeEv := l.closeEv
	l.activeAccepts++
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.activeAccepts--
		evToClose := l.releaseCloseEvLocked()
		l.mu.Unlock()
		if evToClose != 0 {
			_ = windows.CloseHandle(evToClose)
		}
	}()

	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return nil, net.ErrClosed
		}
		h := l.first
		l.first = 0
		l.mu.Unlock()

		if h == 0 {
			var err error
			h, err = createNamedPipeInstance(l.addr, l.sa, false)
			if err != nil {
				return nil, err
			}
		}

		// Pre-create the next listening instance immediately so the pipe never has
		// zero listening instances in the kernel while accepting or returning h.
		l.ensureNextInstance()

		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			_ = windows.CloseHandle(h)
			return nil, fmt.Errorf("CreateEvent: %w", err)
		}
		ov := &windows.Overlapped{HEvent: ev}

		err = windows.ConnectNamedPipe(h, ov)
		if err == nil || errors.Is(err, errorPipeConnected) {
			_ = windows.CloseHandle(ev)
			l.ensureNextInstance()
			peer := queryPipePeer(h)
			return newWinPipeConn(h, l.addr, peer), nil
		}
		if !errors.Is(err, errorIOPending) {
			_ = windows.CloseHandle(ev)
			_ = windows.CloseHandle(h)
			if errors.Is(err, errorNoData) {
				continue
			}
			return nil, fmt.Errorf("ConnectNamedPipe: %w", err)
		}

		handles := []windows.Handle{ev, closeEv}
		idx, werr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if werr != nil || idx == windows.WAIT_OBJECT_0+1 {
			_ = windows.CancelIoEx(h, ov)
			var cancelTransferred uint32
			_ = windows.GetOverlappedResult(h, ov, &cancelTransferred, true)
			_ = windows.CloseHandle(ev)
			_ = windows.CloseHandle(h)
			if werr != nil {
				return nil, fmt.Errorf("WaitForMultipleObjects: %w", werr)
			}
			return nil, net.ErrClosed
		}

		var transferred uint32
		gerr := windows.GetOverlappedResult(h, ov, &transferred, false)
		_ = windows.CloseHandle(ev)
		if gerr != nil {
			_ = windows.CloseHandle(h)
			if errors.Is(gerr, errorOperationAborted) {
				return nil, net.ErrClosed
			}
			if errors.Is(gerr, errorNoData) || errors.Is(gerr, errorBrokenPipe) {
				continue
			}
			return nil, fmt.Errorf("GetOverlappedResult(ConnectNamedPipe): %w", gerr)
		}

		l.ensureNextInstance()
		peer := queryPipePeer(h)
		return newWinPipeConn(h, l.addr, peer), nil
	}
}

func queryPipePeer(h windows.Handle) PeerInfo {
	var pid uint32
	r1, _, err := procGetNamedPipeClientProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return PeerInfo{Verified: false, Reason: fmt.Sprintf("GetNamedPipeClientProcessId: %v", err)}
	}
	peer := PeerInfo{PID: pid}
	proc, oerr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if oerr != nil {
		peer.Reason = fmt.Sprintf("OpenProcess(%d): %v", pid, oerr)
		return peer
	}
	defer func() { _ = windows.CloseHandle(proc) }()

	buf := make([]uint16, windows.MAX_PATH*4)
	size := uint32(len(buf))
	if qerr := windows.QueryFullProcessImageName(proc, 0, &buf[0], &size); qerr != nil {
		peer.Reason = fmt.Sprintf("QueryFullProcessImageName(%d): %v", pid, qerr)
		return peer
	}
	peer.ImagePath = windows.UTF16ToString(buf[:size])
	// Unsigned build: path is recorded and matched against AllowedCallerDir,
	// not cryptographically attested via Authenticode.
	peer.Verified = true
	return peer
}

type winPipeAddr string

func (a winPipeAddr) Network() string { return "pipe" }
func (a winPipeAddr) String() string  { return string(a) }

type winPipeConn struct {
	h      windows.Handle
	addr   string
	peer   PeerInfo
	closed atomic.Bool

	readMu     sync.Mutex
	readEv     windows.Handle
	readWakeEv windows.Handle
	writeMu    sync.Mutex
	writeEv    windows.Handle
	readDL     atomic.Int64 // unix nanos, 0 means none
	writeDL    atomic.Int64
	closeMu    sync.Mutex
}

func ensureManualResetEvent(ev *windows.Handle) (windows.Handle, error) {
	if *ev != 0 {
		return *ev, nil
	}
	h, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	*ev = h
	return h, nil
}

func newWinPipeConn(h windows.Handle, addr string, peer PeerInfo) *winPipeConn {
	return &winPipeConn{
		h:    h,
		addr: addr,
		peer: peer,
	}
}

func (c *winPipeConn) Peer() PeerInfo { return c.peer }
func (c *winPipeConn) LocalAddr() net.Addr {
	return winPipeAddr(c.addr)
}
func (c *winPipeConn) RemoteAddr() net.Addr {
	return winPipeAddr(fmt.Sprintf("%s#pid=%d", c.addr, c.peer.PID))
}

func (c *winPipeConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}

func (c *winPipeConn) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		c.readDL.Store(0)
	} else {
		c.readDL.Store(t.UnixNano())
	}
	c.closeMu.Lock()
	wake := c.readWakeEv
	if wake != 0 && !c.closed.Load() {
		_ = windows.SetEvent(wake)
	}
	c.closeMu.Unlock()
	return nil
}

func (c *winPipeConn) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		c.writeDL.Store(0)
	} else {
		c.writeDL.Store(t.UnixNano())
	}
	return nil
}

func (c *winPipeConn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	c.closeMu.Lock()
	h := c.h
	c.h = 0
	// Zero readWakeEv under closeMu so concurrent SetReadDeadline never signals a closed handle.
	wakeEv := c.readWakeEv
	c.readWakeEv = 0
	c.closeMu.Unlock()

	var closeErr error
	if h != 0 {
		_ = windows.CancelIoEx(h, nil)
		// Avoid FlushFileBuffers here because it can block indefinitely if the peer stops reading.
		_ = windows.DisconnectNamedPipe(h)
		closeErr = windows.CloseHandle(h)
	}

	// Acquire readMu/writeMu only after closing h and releasing closeMu so in-flight
	// I/O has been canceled and cannot race with closing the reusable event handles.
	c.readMu.Lock()
	readEv := c.readEv
	c.readEv = 0
	c.readMu.Unlock()
	if wakeEv != 0 {
		if err := windows.CloseHandle(wakeEv); err != nil && closeErr == nil {
			closeErr = err
		}
	}
	if readEv != 0 {
		if err := windows.CloseHandle(readEv); err != nil && closeErr == nil {
			closeErr = err
		}
	}

	c.writeMu.Lock()
	writeEv := c.writeEv
	c.writeEv = 0
	c.writeMu.Unlock()
	if writeEv != 0 {
		if err := windows.CloseHandle(writeEv); err != nil && closeErr == nil {
			closeErr = err
		}
	}

	return closeErr
}

func (c *winPipeConn) handle() (windows.Handle, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	c.closeMu.Lock()
	h := c.h
	c.closeMu.Unlock()
	if h == 0 {
		return 0, net.ErrClosed
	}
	return h, nil
}

func (c *winPipeConn) waitTimeoutMs(dlNanos int64) (uint32, bool) {
	if dlNanos == 0 {
		return windows.INFINITE, false
	}
	rem := time.Until(time.Unix(0, dlNanos))
	if rem <= 0 {
		return 0, true
	}
	ms := rem.Milliseconds()
	if ms == 0 {
		return 1, false
	}
	return uint32(ms), false
}

func (c *winPipeConn) ensureReadEvents() (windows.Handle, windows.Handle, error) {
	ev, err := ensureManualResetEvent(&c.readEv)
	if err != nil {
		return 0, 0, err
	}
	c.closeMu.Lock()
	if c.closed.Load() {
		c.closeMu.Unlock()
		return 0, 0, net.ErrClosed
	}
	if c.readWakeEv == 0 {
		w, werr := windows.CreateEvent(nil, 1, 0, nil)
		if werr != nil {
			c.closeMu.Unlock()
			return 0, 0, werr
		}
		c.readWakeEv = w
	}
	wakeEv := c.readWakeEv
	c.closeMu.Unlock()
	return ev, wakeEv, nil
}

func (c *winPipeConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()

	h, err := c.handle()
	if err != nil {
		return 0, err
	}
	waitMs, expired := c.waitTimeoutMs(c.readDL.Load())
	if expired {
		return 0, errTimeout{}
	}

	ev, wakeEv, err := c.ensureReadEvents()
	if err != nil {
		return 0, err
	}
	if err := windows.ResetEvent(ev); err != nil {
		return 0, err
	}
	if err := windows.ResetEvent(wakeEv); err != nil {
		return 0, err
	}
	// Re-check deadline after resetting wakeEv so a concurrent SetReadDeadline is never missed.
	waitMs, expired = c.waitTimeoutMs(c.readDL.Load())
	if expired {
		return 0, errTimeout{}
	}

	ov := &windows.Overlapped{HEvent: ev}
	var n uint32
	err = windows.ReadFile(h, p, &n, ov)
	if err == nil {
		return int(n), nil
	}
	if errors.Is(err, errorMoreData) {
		return int(n), nil
	}
	if errors.Is(err, errorBrokenPipe) || errors.Is(err, errorNoData) {
		return 0, io.EOF
	}
	if !errors.Is(err, errorIOPending) {
		return 0, err
	}

	handles := []windows.Handle{ev, wakeEv}
	for {
		res, werr := windows.WaitForMultipleObjects(handles, false, waitMs)
		if werr != nil {
			_ = windows.CancelIoEx(h, ov)
			_ = windows.GetOverlappedResult(h, ov, &n, true)
			return 0, werr
		}
		if res == uint32(windows.WAIT_OBJECT_0)+1 {
			_ = windows.ResetEvent(wakeEv)
			waitMs, expired = c.waitTimeoutMs(c.readDL.Load())
			if expired {
				_ = windows.CancelIoEx(h, ov)
				gerr := windows.GetOverlappedResult(h, ov, &n, true)
				if gerr == nil && n > 0 {
					return int(n), nil
				}
				if errors.Is(gerr, errorBrokenPipe) || errors.Is(gerr, errorNoData) || errors.Is(gerr, windows.ERROR_HANDLE_EOF) {
					return int(n), io.EOF
				}
				return 0, errTimeout{}
			}
			continue
		}
		if res == uint32(windows.WAIT_TIMEOUT) {
			_ = windows.CancelIoEx(h, ov)
			gerr := windows.GetOverlappedResult(h, ov, &n, true)
			if gerr == nil && n > 0 {
				return int(n), nil
			}
			if errors.Is(gerr, errorBrokenPipe) || errors.Is(gerr, errorNoData) || errors.Is(gerr, windows.ERROR_HANDLE_EOF) {
				return int(n), io.EOF
			}
			return 0, errTimeout{}
		}
		break
	}
	gerr := windows.GetOverlappedResult(h, ov, &n, false)
	if gerr != nil {
		if errors.Is(gerr, errorBrokenPipe) || errors.Is(gerr, errorNoData) || errors.Is(gerr, windows.ERROR_HANDLE_EOF) {
			return int(n), io.EOF
		}
		if errors.Is(gerr, errorMoreData) {
			return int(n), nil
		}
		if errors.Is(gerr, errorOperationAborted) {
			return 0, net.ErrClosed
		}
		return int(n), gerr
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

func (c *winPipeConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	h, err := c.handle()
	if err != nil {
		return 0, err
	}
	waitMs, expired := c.waitTimeoutMs(c.writeDL.Load())
	if expired {
		return 0, errTimeout{}
	}

	ev, err := ensureManualResetEvent(&c.writeEv)
	if err != nil {
		return 0, err
	}
	if err := windows.ResetEvent(ev); err != nil {
		return 0, err
	}

	ov := &windows.Overlapped{HEvent: ev}
	var n uint32
	err = windows.WriteFile(h, p, &n, ov)
	if err == nil {
		return int(n), nil
	}
	if !errors.Is(err, errorIOPending) {
		return int(n), err
	}

	res, werr := windows.WaitForSingleObject(ev, waitMs)
	if werr != nil {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, &n, true)
		return int(n), werr
	}
	if res == uint32(windows.WAIT_TIMEOUT) {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, &n, true)
		return int(n), errTimeout{}
	}
	gerr := windows.GetOverlappedResult(h, ov, &n, false)
	if gerr != nil {
		if errors.Is(gerr, errorOperationAborted) {
			return int(n), net.ErrClosed
		}
		return int(n), gerr
	}
	return int(n), nil
}

type errTimeout struct{}

func (errTimeout) Error() string   { return "i/o timeout" }
func (errTimeout) Timeout() bool   { return true }
func (errTimeout) Temporary() bool { return true }
