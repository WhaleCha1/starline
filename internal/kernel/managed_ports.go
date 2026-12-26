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
	return allocateControllerPortWithListen(preferred, net.Listen)
}

func allocateControllerPortWithListen(preferred int, listen func(network, addr string) (net.Listener, error)) (int, error) {
	if preferred > 0 && preferred <= 65535 {
		if checkDualStackTCPPortAvailable(preferred, listen) == nil {
			return preferred, nil
		}
	}
	const maxEphemeralAttempts = 8
	var lastPort int
	for i := 0; i < maxEphemeralAttempts; i++ {
		ln, err := listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		addr, ok := ln.Addr().(*net.TCPAddr)
		if !ok || addr == nil {
			_ = ln.Close()
			return 0, errors.New("unexpected non-TCP listener address")
		}
		port := addr.Port
		_ = ln.Close()
		lastPort = port
		if ln6, err := listen("tcp6", fmt.Sprintf("[::1]:%d", port)); err != nil {
			if isAddrInUseErr(err) {
				continue
			}
		} else {
			_ = ln6.Close()
		}
		return port, nil
	}
	if lastPort > 0 {
		return 0, fmt.Errorf("failed to allocate dual-stack loopback controller port (last busy on IPv6: %d)", lastPort)
	}
	return 0, errors.New("failed to allocate loopback controller port")
}
