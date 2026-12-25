package kernel

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
)

// checkTCPPortAvailable verifies that port is free on loopback IPv4 (127.0.0.1)
// and IPv6 ([::1]). IPv6 bind failures other than address-in-use (e.g. IPv6
// disabled on the host) are tolerated.
func checkTCPPortAvailable(port int) error {
	return checkDualStackTCPPortAvailable(port, net.Listen)
}

func checkDualStackTCPPortAvailable(port int, listen func(network, addr string) (net.Listener, error)) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port: %d", port)
	}
	if ln4, err := listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
		return err
	} else {
		_ = ln4.Close()
	}
	if ln6, err := listen("tcp6", fmt.Sprintf("[::1]:%d", port)); err != nil {
		if isAddrInUseErr(err) {
			return err
		}
	} else {
		_ = ln6.Close()
	}
	return nil
}

func isAddrInUseErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "address already in use") ||
		strings.Contains(lower, "only one usage of each socket address")
}

// selectMixedPort chooses a free loopback port starting at basePort.
// Under PortStrategyStrict it returns ErrPortInUse{Port: basePort} if busy.
// Under PortStrategyAutoFallback it probes up to MaxPortFallbackAttempts consecutive
// ports above basePort before returning ErrPortInUse{Port: basePort}.
func selectMixedPort(basePort, preferredPort int, strategy string, probe func(int) error) (port int, autoShifted bool, err error) {
	if basePort <= 0 || basePort > 65535 {
		basePort = DefaultMixedPort
	}
	if probe == nil {
		probe = checkTCPPortAvailable
	}
	if probe(basePort) == nil {
		return basePort, preferredPort > 0 && basePort != preferredPort, nil
	}
	if NormalizePortStrategy(strategy) == PortStrategyStrict {
		return 0, false, ErrPortInUse{Port: basePort}
	}
	for i := 1; i <= MaxPortFallbackAttempts; i++ {
		cand := basePort + i
		if cand > 65535 {
			break
		}
		if probe(cand) == nil {
			return cand, true, nil
		}
	}
	return 0, false, ErrPortInUse{Port: basePort}
}

func allocateControllerPort(preferred int) (int, error) {
	if preferred > 0 && preferred <= 65535 {
		if ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
			_ = ln.Close()
			return preferred, nil
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	addr := ln.Addr().(*net.TCPAddr)
	port := addr.Port
	_ = ln.Close()
	return port, nil
}
