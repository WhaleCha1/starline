package netguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIsBlockedIP(t *testing.T) {
	cases := []struct {
		ip            string
		allowLoopback bool
		wantBlocked   bool
	}{
		{"127.0.0.1", false, true},
		{"127.0.0.1", true, false},
		{"::1", false, true},
		{"::1", true, false},
		{"::ffff:127.0.0.1", false, true},
		{"::ffff:127.0.0.1", true, false},
		{"10.0.0.1", false, true},
		{"172.16.5.4", false, true},
		{"172.31.255.255", false, true},
		{"192.168.1.10", false, true},
		{"169.254.169.254", false, true},
		{"::ffff:169.254.169.254", false, true},
		{"100.64.0.1", false, true},
		{"100.127.255.254", false, true},
		{"0.0.0.0", false, true},
		{"0.1.2.3", false, true},
		{"::", false, true},
		{"fe80::1", false, true},
		{"fc00::1", false, true},
		{"fd12:3456:789a::1", false, true},
		{"224.0.0.1", false, true},
		{"ff02::1", false, true},
		{"255.255.255.255", false, true},
		// Public documentation / routable IPs.
		{"93.184.216.34", false, false},
		{"1.1.1.1", false, false},
		{"2606:2800:220:1:248:1893:25c8:1946", false, false},
		{"172.32.0.1", false, false},
		{"100.63.255.255", false, false},
	}

	for _, tc := range cases {
		ip := net.ParseIP(tc.ip)
		got := IsBlockedIP(ip, tc.allowLoopback)
		if got != tc.wantBlocked {
			t.Errorf("IsBlockedIP(%s, allowLoopback=%v) = %v, want %v", tc.ip, tc.allowLoopback, got, tc.wantBlocked)
		}
	}
}

func TestValidateURLWithOptions(t *testing.T) {
	ctx := context.Background()
	fakeLookup := func(_ context.Context, _, host string) ([]net.IP, error) {
		switch host {
		case "pub.example":
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		case "rebind.example":
			return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("192.168.1.5")}, nil
		case "empty.example":
			return nil, nil
		default:
			return nil, fmt.Errorf("unknown host %s", host)
		}
	}
	opts := Options{LookupIP: fakeLookup}

	if err := ValidateURLWithOptions(ctx, "https://pub.example/sub", opts); err != nil {
		t.Fatalf("expected public URL allowed, got %v", err)
	}
	for _, bad := range []string{
		"",
		"file:///etc/passwd",
		"ftp://pub.example/file",
		"gopher://pub.example/1",
		"http://127.0.0.1:8080/",
		"http://[::1]:8080/",
		"http://[::ffff:127.0.0.1]/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://100.64.0.1/",
		"http://rebind.example/",
		"http://empty.example/",
	} {
		if err := ValidateURLWithOptions(ctx, bad, opts); err == nil {
			t.Errorf("expected URL %q to be blocked", bad)
		}
	}
}

func TestNewSafeHTTPClientBlocksRedirectAndDNSRebinding(t *testing.T) {
	// 1. Redirect to blocked IP is stopped.
	privateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret"))
	}))
	defer privateSrv.Close()

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirSrv.Close()

	client := NewSafeHTTPClient(Options{AllowLoopbackForTest: true})
	if _, err := client.Get(redirSrv.URL); err == nil {
		t.Fatalf("expected redirect to metadata IP to be blocked")
	}

	// 2. Too many redirects (>5) are stopped.
	var chainSrv *httptest.Server
	chainSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var hop int
		_, _ = fmt.Sscanf(r.URL.Path, "/hop/%d", &hop)
		if hop >= 10 {
			_, _ = w.Write([]byte("done"))
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/hop/%d", chainSrv.URL, hop+1), http.StatusFound)
	}))
	defer chainSrv.Close()
	if _, err := client.Get(chainSrv.URL + "/hop/0"); err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Fatalf("expected redirect limit error, got %v", err)
	}

	// 3. DNS rebinding: pre-flight ValidateURLWithOptions sees a public IP,
	// dial-time LookupIP flips to loopback -> DialContext must block it.
	var calls atomic.Int32
	rebindOpts := Options{
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			if calls.Add(1) == 1 {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			}
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		},
		DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			t.Fatalf("DialContext must not be called for rebound IP %s", addr)
			return nil, errors.New("should not dial")
		},
	}
	if err := ValidateURLWithOptions(context.Background(), "http://flip.example/data", rebindOpts); err != nil {
		t.Fatalf("expected pre-flight public lookup to succeed, got %v", err)
	}
	rebindClient := NewSafeHTTPClient(rebindOpts)
	if _, err := rebindClient.Get("http://flip.example/data"); err == nil {
		t.Fatalf("expected DNS rebinding attempt to be blocked in DialContext")
	}

	// 4. DialContext receives the pinned validated IP, not the hostname.
	var dialedAddr string
	pinClient := NewSafeHTTPClient(Options{
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		},
		DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialedAddr = addr
			return nil, errors.New("stop after capture")
		},
	})
	_, _ = pinClient.Get("http://pin.example:8080/data")
	if dialedAddr != "93.184.216.34:8080" {
		t.Fatalf("DialContext got %q, want pinned IP 93.184.216.34:8080", dialedAddr)
	}

	// 5. Read loopback succeeds when AllowLoopbackForTest is set.
	resp, err := client.Get(privateSrv.URL)
	if err != nil {
		t.Fatalf("loopback test request failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := ReadLimited(resp.Body, 16)
	if err != nil || string(body) != "secret" {
		t.Fatalf("unexpected body=%q err=%v", string(body), err)
	}
}

func TestReadLimited(t *testing.T) {
	got, err := ReadLimited(bytes.NewReader([]byte("hello")), 5)
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadLimited exact boundary: got=%q err=%v", string(got), err)
	}
	if _, err := ReadLimited(bytes.NewReader([]byte("hello!")), 5); err == nil {
		t.Fatalf("expected error when payload exceeds maxBytes")
	}
	if _, err := ReadLimited(bytes.NewReader([]byte("x")), 0); err == nil {
		t.Fatalf("expected error for invalid maxBytes=0")
	}
}
