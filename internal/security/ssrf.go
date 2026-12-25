package security

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrSSRFBlocked indicates a request was rejected by anti-SSRF controls.
var ErrSSRFBlocked = errors.New("ssrf protection blocked request")

// Options configures SafeHTTPClient behavior.
type Options struct {
	AllowNonStandardPorts bool
	DialTimeout           time.Duration
	RequestTimeout        time.Duration
	MaxRedirects          int
	UserAgent             string
}

var blockedPrefixes = mustParsePrefixes([]string{
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.168.0.0/16",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"224.0.0.0/4",
	"240.0.0.0/4",
	"::/128",
	"::1/128",
	"100::/64",
	"2001:db8::/32",
	"2001:10::/28",
	"fc00::/7",
	"fe80::/10",
	"ff00::/8",
})

func mustParsePrefixes(raw []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			panic(fmt.Sprintf("invalid prefix %q: %v", s, err))
		}
		out = append(out, p)
	}
	return out
}

// IsBlockedIP returns true for any non-public, loopback, private, link-local,
// CGNAT, multicast, reserved, or IPv4-mapped non-public address.
func IsBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	// Drop IPv6 zone and unwrap ::ffff:a.b.c.d so IPv4 rules apply consistently.
	addr = addr.WithZone("").Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidateURL checks scheme, hostname, port, and literal IP safety.
func ValidateURL(rawURL string, allowNonStdPorts bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid url: %v", ErrSSRFBlocked, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrSSRFBlocked, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: empty hostname", ErrSSRFBlocked)
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return nil, fmt.Errorf("%w: localhost host forbidden", ErrSSRFBlocked)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if IsBlockedIP(ip) {
			return nil, fmt.Errorf("%w: blocked target ip %s", ErrSSRFBlocked, ip)
		}
	}
	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%w: invalid port %q", ErrSSRFBlocked, portStr)
		}
		if !allowNonStdPorts && port != 80 && port != 443 {
			return nil, fmt.Errorf("%w: disallowed port %d", ErrSSRFBlocked, port)
		}
	}
	return u, nil
}

// controlCheckIP enforces anti-SSRF at TCP connect() time, after DNS resolution,
// eliminating DNS rebinding TOCTOU windows.
func controlCheckIP(_ string, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: invalid dial address %q", ErrSSRFBlocked, address)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: non-ip dial address %q", ErrSSRFBlocked, host)
	}
	if IsBlockedIP(ip) {
		return fmt.Errorf("%w: blocked resolved ip %s", ErrSSRFBlocked, ip)
	}
	return nil
}

// SafeHTTPClient constructs an *http.Client that enforces anti-SSRF controls on
// initial requests, DNS resolution, and every redirect hop.
func SafeHTTPClient(opts Options) *http.Client {
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = 5 * time.Second
	}
	reqTimeout := opts.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = 15 * time.Second
	}
	maxRedirects := opts.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = 5
	}

	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
		Control:   controlCheckIP,
	}
	transport := &http.Transport{
		Proxy:                 nil, // Never allow implicit HTTP_PROXY/HTTPS_PROXY bypass.
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   reqTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("%w: too many redirects (%d)", ErrSSRFBlocked, len(via))
			}
			if _, err := ValidateURL(req.URL.String(), opts.AllowNonStandardPorts); err != nil {
				return err
			}
			return nil
		},
	}
}

// ValidateAndDo validates the request URL before executing it with client.
func ValidateAndDo(ctx context.Context, client *http.Client, req *http.Request, allowNonStdPorts bool) (*http.Response, error) {
	if _, err := ValidateURL(req.URL.String(), allowNonStdPorts); err != nil {
		return nil, err
	}
	return client.Do(req.WithContext(ctx))
}

// Fetch executes req via client and reads at most maxBytes from the response body.
func Fetch(ctx context.Context, client *http.Client, req *http.Request, maxBytes int64) (*http.Response, []byte, error) {
	if req == nil || req.URL == nil {
		return nil, nil, fmt.Errorf("%w: nil request", ErrSSRFBlocked)
	}
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if maxBytes <= 0 {
		maxBytes = 5 << 20
	}
	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return resp, nil, err
	}
	if int64(len(data)) > maxBytes {
		return resp, nil, fmt.Errorf("response body exceeds limit of %d bytes", maxBytes)
	}
	return resp, data, nil
}

// NewUnsafeTestClient returns a plain HTTP client for unit tests targeting httptest.NewServer.
// It must NEVER be wired into production config or API handlers.
func NewUnsafeTestClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &http.Client{Timeout: timeout}
}
