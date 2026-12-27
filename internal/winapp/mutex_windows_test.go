//go:build windows

package winapp

import (
	"fmt"
	"os"
	"testing"
)

func TestSingleInstanceMutex(t *testing.T) {
	// A running desktop instance must not affect this lifecycle test.
	name := fmt.Sprintf("%s-test-%d", MutexName(), os.Getpid())
	release, already, err := acquireNamedMutex(name)
	if err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	if already {
		t.Fatalf("expected first acquire to succeed, got alreadyRunning=true")
	}
	if release == nil {
		t.Fatalf("expected non-nil release func")
	}

	release2, already2, err := acquireNamedMutex(name)
	if err != nil {
		release()
		t.Fatalf("second acquire failed: %v", err)
	}
	if !already2 {
		if release2 != nil {
			release2()
		}
		release()
		t.Fatalf("expected second acquire to report alreadyRunning=true")
	}

	release()
	// Releasing twice must be safe.
	release()

	release3, already3, err := acquireNamedMutex(name)
	if err != nil {
		t.Fatalf("third acquire after release failed: %v", err)
	}
	if already3 {
		t.Fatalf("expected acquire after release to succeed")
	}
	if release3 != nil {
		release3()
	}
}
