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
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
		// RFC 6890 special-purpose & IPv4-embedding IPv6 transition prefixes.
		{"192.0.0.1", false, true},
		{"192.0.2.1", false, true},
		{"198.51.100.1", false, true},
		{"203.0.113.1", false, true},
		{"240.0.0.1", false, true},
		{"::127.0.0.1", false, true},
		{"::10.0.0.1", false, true},
		{"64:ff9b::127.0.0.1", false, true},
		{"64:ff9b::169.254.169.254", false, true},
		{"64:ff9b:1::1", false, true},
		{"2001::1", false, true},
		{"2002:7f00:0001::", false, true},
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

func TestNewSafeHTTPClientBlocksHTTPSDowngrade(t *testing.T) {
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("plaintext"))
	}))
	defer httpSrv.Close()

	httpsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, httpSrv.URL, http.StatusFound)
	}))
	defer httpsSrv.Close()

	client := NewSafeHTTPClient(Options{AllowLoopbackForTest: true})
	if tr, ok := client.Transport.(*http.Transport); ok {
		if srcTr, ok := httpsSrv.Client().Transport.(*http.Transport); ok {
			tr.TLSClientConfig = srcTr.TLSClientConfig.Clone()
		}
	}
	_, err := client.Get(httpsSrv.URL)
	if err == nil {
		t.Fatal("expected HTTPS -> HTTP redirect downgrade to be blocked")
	}
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("expected ErrBlocked, got %v", err)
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

func TestFakeIPIsNotBlocked(t *testing.T) {
	if IsBlockedIP(net.ParseIP("198.18.0.1"), false) {
		t.Fatal("198.18.0.1 (TUN fake-ip) must NOT be blocked")
	}
	if IsBlockedIP(net.ParseIP("198.19.255.254"), false) {
		t.Fatal("198.19.255.254 (TUN fake-ip) must NOT be blocked")
	}
}

func TestErrBlockedSentinel(t *testing.T) {
	err := ValidateURLWithOptions(context.Background(), "http://127.0.0.1:8080/", Options{})
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("expected errors.Is(err, ErrBlocked), got %v", err)
	}
	err = ValidateURLWithOptions(context.Background(), "ftp://93.184.216.34/", Options{})
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("expected errors.Is(err, ErrBlocked) for scheme, got %v", err)
	}
}

func TestIPCacheBoundsAndTTL(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	c := newIPCache(10*time.Second, 2, func() time.Time { return now })

	ip1 := []net.IP{net.ParseIP("93.184.216.34")}
	c.set("Example.COM", ip1)

	// Mutating original slice must not corrupt cache.
	ip1[0][len(ip1[0])-1] = 99
	got, ok := c.get("example.com")
	if !ok || len(got) != 1 || got[0].String() != "93.184.216.34" {
		t.Fatalf("unexpected cache hit: ok=%v got=%v", ok, got)
	}

	// Fill past maxEntries (2) -> oldest expiry evicted.
	now = now.Add(2 * time.Second)
	c.set("second.com", []net.IP{net.ParseIP("1.1.1.1")})
	now = now.Add(2 * time.Second)
	c.set("third.com", []net.IP{net.ParseIP("8.8.8.8")})

	if len(c.entries) != 2 {
		t.Fatalf("expected bounded cache size 2, got %d", len(c.entries))
	}
	if _, ok := c.get("example.com"); ok {
		t.Fatal("expected oldest entry example.com to be evicted")
	}
	if _, ok := c.get("second.com"); !ok {
		t.Fatal("expected second.com to remain cached")
	}

	// Advance past TTL -> expired entries miss and are removed.
	now = now.Add(15 * time.Second)
	if _, ok := c.get("third.com"); ok {
		t.Fatal("expected third.com to expire after TTL")
	}
}

func TestNewSafeHTTPClientPerIPSubTimeoutAndDNSCache(t *testing.T) {
	// 1. Per-IP dial sub-timeout prevents one blackholed IP from burning the full client timeout.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	_, srvPort, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	var dialed []string
	var start = time.Now()
	client := NewSafeHTTPClient(Options{
		Timeout:          5 * time.Second,
		PerIPDialTimeout: 60 * time.Millisecond,
		DNSCacheTTL:      10 * time.Second,
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("93.184.216.35")}, nil
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			if strings.HasPrefix(addr, "93.184.216.34:") {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			var d net.Dialer
			return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", srvPort))
		},
	})

	resp, err := client.Get("http://dual.example:" + srvPort + "/sub")
	if err != nil {
		t.Fatalf("expected fallback to second IP to succeed, got %v", err)
	}
	_ = resp.Body.Close()
	elapsed := time.Since(start)
	if len(dialed) != 2 {
		t.Fatalf("expected 2 dial attempts, got %v", dialed)
	}
	if elapsed > time.Second {
		t.Fatalf("per-IP sub-timeout failed: elapsed %v (expected << 5s)", elapsed)
	}

	// 2. CheckRedirect + DialContext share the client's short-TTL DNS cache (1 lookup, not 2).
	var hopLookups atomic.Int32
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://cached-hop.example:"+srvPort+"/final", http.StatusFound)
	}))
	defer redirSrv.Close()
	_, redirPort, _ := net.SplitHostPort(redirSrv.Listener.Addr().String())

	cacheClient := NewSafeHTTPClient(Options{
		AllowLoopbackForTest: true,
		Timeout:              5 * time.Second,
		DNSCacheTTL:          10 * time.Second,
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			if host == "cached-hop.example" {
				hopLookups.Add(1)
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			}
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var d net.Dialer
			if strings.HasPrefix(addr, "93.184.216.34:") {
				return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", srvPort))
			}
			return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", redirPort))
		},
	})
	resp2, err := cacheClient.Get(redirSrv.URL)
	if err != nil {
		t.Fatalf("cached redirect request failed: %v", err)
	}
	_ = resp2.Body.Close()
	if got := hopLookups.Load(); got != 1 {
		t.Fatalf("expected 1 DNS lookup for cached-hop.example across CheckRedirect+DialContext, got %d", got)
	}
}

func TestNetGuardEdgeCasesAndProxyEnvBypass(t *testing.T) {
	// 1. Additional IPv4-mapped private IPv6 & RFC 6890 / transition prefixes.
	for _, raw := range []string{
		"::ffff:10.0.0.1",
		"::ffff:0.0.0.0",
		"::ffff:192.168.1.1",
		"192.0.0.1",
		"192.0.2.1",
		"198.51.100.1",
		"203.0.113.1",
		"240.0.0.1",
		"64:ff9b::127.0.0.1",
		"2002:7f00:0001::",
		"2001::1",
	} {
		ip := net.ParseIP(raw)
		if !IsBlockedIP(ip, false) {
			t.Errorf("IsBlockedIP(%s, false) = false, want true", raw)
		}
	}

	// 2. IPv6 zone ID, dec/hex/octal IPv4 forms, credentialed loopback URL, and valid bracketed IPv6 literal.
	ctx := context.Background()
	opts := Options{
		LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
			switch host {
			case "2130706433", "0x7f000001", "0177.0.0.1":
				return []net.IP{net.ParseIP("127.0.0.1")}, nil
			default:
				return nil, fmt.Errorf("unexpected lookup for %s", host)
			}
		},
	}
	for _, bad := range []string{
		"http://[fe80::1%25eth0]/",
		"http://2130706433/",
		"http://0x7f000001/",
		"http://0177.0.0.1/",
		"http://user:pass@127.0.0.1/",
		"http://user:pass@[::1]:8080/",
	} {
		if err := ValidateURLWithOptions(ctx, bad, opts); err == nil {
			t.Errorf("expected URL %q to be blocked", bad)
		}
	}
	if err := ValidateURLWithOptions(ctx, "http://[2606:2800:220:1:248:1893:25c8:1946]/", opts); err != nil {
		t.Errorf("expected public bracketed IPv6 literal allowed, got %v", err)
	}

	// 3. HTTP_PROXY / HTTPS_PROXY environment variables must NEVER bypass netguard.
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		http.Error(w, "proxy must not be used", http.StatusBadGateway)
	}))
	defer proxySrv.Close()
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	t.Setenv("https_proxy", proxySrv.URL)

	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("direct-ok"))
	}))
	defer targetSrv.Close()
	noProxyClient := NewSafeHTTPClient(Options{
		AllowLoopbackForTest: true,
		Timeout:              3 * time.Second,
	})
	resp, err := noProxyClient.Get(targetSrv.URL)
	if err != nil {
		t.Fatalf("safe client request failed: %v", err)
	}
	_ = resp.Body.Close()
	if proxyHits.Load() != 0 {
		t.Fatalf("expected HTTP(S)_PROXY env vars ignored (0 hits), got %d", proxyHits.Load())
	}

	// 4. Concurrent ipCache reads/writes/evictions under -race.
	cache := newIPCache(50*time.Millisecond, 8, time.Now)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				host := fmt.Sprintf("h-%d.example", (id*17+i)%16)
				cache.set(host, []net.IP{net.ParseIP("93.184.216.34")})
				_, _ = cache.get(host)
			}
		}(g)
	}
	wg.Wait()
}
