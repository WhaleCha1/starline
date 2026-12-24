package secret

import (
	"bytes"
	"errors"
	"runtime"
	"testing"
)

func TestProtectUnprotect(t *testing.T) {
	if runtime.GOOS != "windows" {
		if Available() {
			t.Fatalf("expected Available()=false on %s", runtime.GOOS)
		}
		if _, err := Protect([]byte("hello")); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable from Protect, got %v", err)
		}
		if _, err := Unprotect([]byte("hello")); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable from Unprotect, got %v", err)
		}
		return
	}

	if !Available() {
		t.Fatal("expected Available()=true on windows")
	}

	cases := []struct {
		name string
		data []byte
	}{
		{"empty", []byte{}},
		{"ascii", []byte("https://sub.example.invalid/feed?token=secret123")},
		{"utf8", []byte("配置密钥-测试内容-🔐")},
		{"binary", []byte{0x00, 0x01, 0x02, 0xfe, 0xff, 0x7f, 0x80}},
		{"large", bytes.Repeat([]byte("A1b2C3d4"), 8192)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct, err := Protect(tc.data)
			if err != nil {
				t.Fatalf("Protect: %v", err)
			}
			if len(tc.data) > 0 && bytes.Equal(ct, tc.data) {
				t.Fatal("ciphertext must differ from plaintext")
			}
			pt, err := Unprotect(ct)
			if err != nil {
				t.Fatalf("Unprotect: %v", err)
			}
			if !bytes.Equal(pt, tc.data) {
				t.Fatalf("round-trip mismatch: got %d bytes, want %d bytes", len(pt), len(tc.data))
			}
		})
	}
}

func TestProtectRandomizedAndTamperRejected(t *testing.T) {
	if !Available() {
		t.Skip("DPAPI unavailable on this platform")
	}
	msg := []byte("sensitive-subscription-token-sample")
	ct1, err := Protect(msg)
	if err != nil {
		t.Fatalf("Protect 1: %v", err)
	}
	ct2, err := Protect(msg)
	if err != nil {
		t.Fatalf("Protect 2: %v", err)
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("expected distinct DPAPI ciphertexts across repeated Protect calls")
	}

	tampered := append([]byte(nil), ct1...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := Unprotect(tampered); err == nil {
		t.Fatal("expected Unprotect to reject tampered ciphertext")
	}

	if _, err := Unprotect(ct1[:len(ct1)/2]); err == nil {
		t.Fatal("expected Unprotect to reject truncated ciphertext")
	}
}
