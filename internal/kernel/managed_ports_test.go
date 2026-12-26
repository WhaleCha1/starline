package kernel

import (
	"fmt"
	"net"
	"syscall"
	"testing"
)

type addrListener struct {
	addr *net.TCPAddr
}

func (l addrListener) Accept() (net.Conn, error) { return nil, syscall.EINVAL }
func (l addrListener) Close() error              { return nil }
func (l addrListener) Addr() net.Addr            { return l.addr }

func TestAllocateControllerPortProbesIPv6(t *testing.T) {
	// Preferred port 9097 free on IPv4 but busy on IPv6 -> skip 9097 and pick ephemeral 19098.
	port, err := allocateControllerPortWithListen(9097, func(network, addr string) (net.Listener, error) {
		switch {
		case network == "tcp4" && addr == "127.0.0.1:9097":
			return addrListener{addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9097}}, nil
		case network == "tcp6" && addr == "[::1]:9097":
			return nil, syscall.EADDRINUSE
		case network == "tcp4" && addr == "127.0.0.1:0":
			return addrListener{addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 19098}}, nil
		case network == "tcp6" && addr == "[::1]:19098":
			return addrListener{addr: &net.TCPAddr{IP: net.IPv6loopback, Port: 19098}}, nil
		default:
			return nil, fmt.Errorf("unexpected listen %s %s", network, addr)
		}
	})
	if err != nil {
		t.Fatalf("allocateControllerPortWithListen: %v", err)
	}
	if port != 19098 {
		t.Fatalf("got port %d, want 19098 (skipping IPv6-busy preferred port)", port)
	}

	// Ephemeral candidate busy on IPv6 retries and selects next candidate.
	attempt := 0
	port, err = allocateControllerPortWithListen(0, func(network, addr string) (net.Listener, error) {
		if network == "tcp4" && addr == "127.0.0.1:0" {
			attempt++
			return addrListener{addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 20000 + attempt}}, nil
		}
		if network == "tcp6" && addr == "[::1]:20001" {
			return nil, syscall.EADDRINUSE
		}
		if network == "tcp6" && addr == "[::1]:20002" {
			return addrListener{addr: &net.TCPAddr{IP: net.IPv6loopback, Port: 20002}}, nil
		}
		return nil, fmt.Errorf("unexpected listen %s %s", network, addr)
	})
	if err != nil || port != 20002 || attempt != 2 {
		t.Fatalf("got port=%d attempt=%d err=%v, want 20002/2/nil", port, attempt, err)
	}
}
