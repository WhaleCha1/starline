package main

import (
	"testing"
	"time"
)

func TestServiceIPCTimeoutAllowsLargeProfileReloads(t *testing.T) {
	if serviceProbeTimeout > 2*time.Second {
		t.Fatalf("serviceProbeTimeout too slow for startup probe: %v", serviceProbeTimeout)
	}
	if serviceIPCTimeout < 15*time.Second {
		t.Fatalf("serviceIPCTimeout too short for Reload/Start/SetTUN over Named Pipe: %v", serviceIPCTimeout)
	}
}
