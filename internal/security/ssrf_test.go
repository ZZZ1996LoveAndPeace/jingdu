package security

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestIsBlockedIP(t *testing.T) {
	blocked := []string{
		"0.0.0.0",
		"127.0.0.1",
		"127.255.255.254",
		"10.0.0.1",
		"10.255.255.255",
		"172.16.0.1",
		"172.31.255.255",
		"192.168.0.1",
		"192.168.1.100",
		"169.254.169.254",
		"100.64.0.1",
		"100.127.255.255",
		"192.0.0.1",
		"192.0.2.1",
		"198.51.100.1",
		"203.0.113.1",
		"224.0.0.1",
		"240.0.0.1",
		"::",
		"::1",
		"fc00::1",
		"fd12:3456:789a::1",
		"fe80::1",
		"ff02::1",
		"100::1",
		"2001:db8::1",
		"2001:10::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"::ffff:192.168.1.1",
		"::ffff:10.0.0.5",
		"::ffff:100.64.0.2",
	}
	for _, s := range blocked {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			t.Fatalf("parse %q: %v", s, err)
		}
		if !IsBlockedIP(ip) {
			t.Errorf("expected IP %s to be blocked", s)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"198.18.0.1", // Fake-IP transparent proxy range intentionally allowed
		"2606:4700:4700::1111",
		"::ffff:8.8.8.8",
	}
	for _, s := range allowed {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			t.Fatalf("parse %q: %v", s, err)
		}
		if IsBlockedIP(ip) {
			t.Errorf("expected public IP %s to be allowed", s)
		}
	}
}

func TestValidateURL(t *testing.T) {
	bad := []string{
		"file:///etc/passwd",
		"gopher://127.0.0.1:80/",
		"ftp://example.com/file",
		"http://127.0.0.1/",
		"http://localhost/",
		"http://sub.localhost/",
		"http://[::1]/",
		"http://[::ffff:127.0.0.1]/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://172.16.0.1/",
		"http://192.168.1.1/",
		"http://100.64.0.1/",
		"http://example.com:8080/",
		"https://example.com:22/",
		"http:///no-host",
	}
	for _, raw := range bad {
		if _, err := ValidateURL(raw, false); !errors.Is(err, ErrSSRFBlocked) {
			t.Errorf("ValidateURL(%q) = %v, want ErrSSRFBlocked", raw, err)
		}
	}

	if _, err := ValidateURL("https://example.com/book/1", false); err != nil {
		t.Errorf("expected valid https url to pass, got %v", err)
	}
	if _, err := ValidateURL("http://example.com:8080/book", true); err != nil {
		t.Errorf("expected non-std port allowed when enabled, got %v", err)
	}
	if _, err := ValidateURL("http://127.0.0.1:8080/book", true); !errors.Is(err, ErrSSRFBlocked) {
		t.Errorf("expected loopback blocked even when non-std ports enabled, got %v", err)
	}
}

func TestSafeHTTPClientBlocksLoopbackAndDialer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret"))
	}))
	defer srv.Close()

	client := SafeHTTPClient(Options{
		AllowNonStandardPorts: true, // Even with custom ports enabled, loopback must fail at dial time.
		RequestTimeout:        3 * time.Second,
	})
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Fetch(context.Background(), client, req, 1024); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected SafeHTTPClient to block httptest server, got err=%v", err)
	}
}

func TestSafeHTTPClientControlCheckIP(t *testing.T) {
	// Simulate DNS rebinding returning internal IPs directly to Dialer.Control.
	for _, addr := range []string{"127.0.0.1:80", "192.168.1.5:443", "169.254.169.254:80", "[::1]:80", "[::ffff:10.0.0.1]:80"} {
		if err := controlCheckIP("tcp", addr, nil); !errors.Is(err, ErrSSRFBlocked) {
			t.Errorf("controlCheckIP(%q) = %v, want ErrSSRFBlocked", addr, err)
		}
	}
	if err := controlCheckIP("tcp", "93.184.216.34:443", nil); err != nil {
		t.Errorf("expected public IP dial to pass, got %v", err)
	}
}

func TestSafeHTTPClientCheckRedirect(t *testing.T) {
	client := SafeHTTPClient(Options{MaxRedirects: 2})
	req1, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/secret", nil)
	if err := client.CheckRedirect(req1, []*http.Request{req1}); !errors.Is(err, ErrSSRFBlocked) {
		t.Errorf("redirect to loopback should fail with ErrSSRFBlocked, got %v", err)
	}

	reqOK, _ := http.NewRequest(http.MethodGet, "https://example.com/a", nil)
	if err := client.CheckRedirect(reqOK, []*http.Request{reqOK, reqOK}); !errors.Is(err, ErrSSRFBlocked) {
		t.Errorf("exceeding max redirects should fail with ErrSSRFBlocked, got %v", err)
	}
}

func TestFetchMaxBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 2048)))
	}))
	defer srv.Close()

	client := NewUnsafeTestClient(5 * time.Second)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, _, err := Fetch(context.Background(), client, req, 1024)
	if err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected size limit error, got %v", err)
	}
}
