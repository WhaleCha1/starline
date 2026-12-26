//go:build windows

package secret

import (
	"math"
	"testing"
)

func TestCheckDPAPILength(t *testing.T) {
	if err := checkDPAPILength(0); err != nil {
		t.Fatalf("unexpected error for 0: %v", err)
	}
	if err := checkDPAPILength(math.MaxUint32); err != nil {
		t.Fatalf("unexpected error for MaxUint32: %v", err)
	}
	if err := checkDPAPILength(int(math.MaxUint32) + 1); err == nil {
		t.Fatal("expected error when length exceeds uint32 max")
	}
}
