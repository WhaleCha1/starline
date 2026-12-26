//go:build !windows

package svcpipc

import (
	"context"
	"net"
)

type stubTransport struct{}

func newDefaultTransport(string) Transport {
	return stubTransport{}
}

func (stubTransport) Listen(string) (Listener, error) {
	return nil, ErrUnsupportedPlatform
}

func (stubTransport) Dial(context.Context, string) (net.Conn, error) {
	return nil, ErrUnsupportedPlatform
}

// BuildPipeSDDL returns ErrUnsupportedPlatform on non-Windows platforms.
func BuildPipeSDDL(string) (string, error) {
	return "", ErrUnsupportedPlatform
}

// BuildPipeSDDLForMode returns ErrUnsupportedPlatform on non-Windows platforms.
func BuildPipeSDDLForMode(string, bool) (string, error) {
	return "", ErrUnsupportedPlatform
}

// CurrentProcessUserSID returns ErrUnsupportedPlatform on non-Windows platforms.
func CurrentProcessUserSID() (string, error) {
	return "", ErrUnsupportedPlatform
}
