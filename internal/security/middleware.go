package security

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type gatewayCtxKey struct{}

// GatewayContext carries trusted fnOS unified-gateway metadata from the Unix socket listener.
type GatewayContext struct {
	Prefix  string
	UserID  string
	Name    string
	IsAdmin bool
}

// WithGatewayContext marks a request as coming through the trusted Unix-socket gateway.
func WithGatewayContext(ctx context.Context, gw GatewayContext) context.Context {
	return context.WithValue(ctx, gatewayCtxKey{}, gw)
}

// GatewayFromContext returns trusted gateway metadata if present.
func GatewayFromContext(ctx context.Context) (GatewayContext, bool) {
	gw, ok := ctx.Value(gatewayCtxKey{}).(GatewayContext)
	return gw, ok
}

// GatewayPrefixFrom returns the gateway URL prefix (e.g. "/app/jingdu") or "".
func GatewayPrefixFrom(ctx context.Context) string {
	gw, ok := GatewayFromContext(ctx)
	if !ok {
		return ""
	}
	return gw.Prefix
}

// SecurityHeaders attaches strict default HTTP security headers to all responses.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; font-src 'self' data: blob:; connect-src 'self'; script-src 'self'; frame-ancestors 'self'")
		next.ServeHTTP(w, r)
	})
}

// CSRFGuard blocks cross-site state-changing browser requests targeting loopback.
func CSRFGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
			if sfs == "cross-site" {
				http.Error(w, "cross-site request blocked", http.StatusForbidden)
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				if origin == "null" {
					http.Error(w, "invalid origin", http.StatusForbidden)
					return
				}
				u, err := url.Parse(origin)
				if err != nil {
					http.Error(w, "cross-origin request blocked", http.StatusForbidden)
					return
				}
				_, trustedGW := GatewayFromContext(r.Context())
				if trustedGW {
					// fnOS nginx proxies over Unix socket where r.Host may be internal ("localhost").
					xfh := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
					if !sameHost(u.Host, r.Host) && (xfh == "" || !sameHost(u.Host, xfh)) && sfs != "same-origin" {
						http.Error(w, "cross-origin request blocked", http.StatusForbidden)
						return
					}
				} else if !sameHost(u.Host, r.Host) {
					http.Error(w, "cross-origin request blocked", http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func sameHost(a, b string) bool {
	if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) {
		return true
	}
	ha, pa, errA := net.SplitHostPort(a)
	hb, pb, errB := net.SplitHostPort(b)
	if errA == nil && errB == nil {
		return strings.EqualFold(ha, hb) && pa == pb
	}
	return false
}

// CFAccessVerifier verifies Cloudflare Access RS256 JWT assertions.
type CFAccessVerifier struct {
	TeamDomain string
	Aud        string
	CertsURL   string
	HTTPClient *http.Client

	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
	nowFn     func() time.Time
}

type jwksResponse struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwtClaims struct {
	Aud json.RawMessage `json:"aud"`
	Iss string          `json:"iss"`
	Exp int64           `json:"exp"`
	Nbf int64           `json:"nbf"`
	Sub string          `json:"sub"`
}

// NewCFAccessVerifier constructs a verifier for a Cloudflare Access team and AUD.
// Team can be either "myteam" or "https://myteam.cloudflareaccess.com".
func NewCFAccessVerifier(team, aud string, client *http.Client) *CFAccessVerifier {
	domain := normalizeTeamDomain(team)
	if client == nil {
		client = SafeHTTPClient(Options{RequestTimeout: 10 * time.Second})
	}
	return &CFAccessVerifier{
		TeamDomain: domain,
		Aud:        strings.TrimSpace(aud),
		CertsURL:   domain + "/cdn-cgi/access/certs",
		HTTPClient: client,
		keys:       map[string]*rsa.PublicKey{},
		nowFn:      time.Now,
	}
}

func normalizeTeamDomain(team string) string {
	t := strings.TrimSpace(strings.TrimSuffix(team, "/"))
	if t == "" {
		return ""
	}
	if !strings.HasPrefix(t, "http://") && !strings.HasPrefix(t, "https://") {
		if !strings.Contains(t, ".") {
			t += ".cloudflareaccess.com"
		}
		t = "https://" + t
	}
	return t
}

// Middleware enforces Cloudflare Access JWT verification when TeamDomain and Aud are set.
func (v *CFAccessVerifier) Middleware(next http.Handler) http.Handler {
	if v == nil || v.TeamDomain == "" || v.Aud == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion"))
		if token == "" {
			if c, err := r.Cookie("CF_Authorization"); err == nil {
				token = strings.TrimSpace(c.Value)
			}
		}
		if token == "" {
			http.Error(w, "missing cloudflare access token", http.StatusUnauthorized)
			return
		}
		if err := v.VerifyToken(token); err != nil {
			http.Error(w, "invalid cloudflare access token", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// VerifyToken parses and validates an RS256 Cloudflare Access JWT.
func (v *CFAccessVerifier) VerifyToken(token string) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("malformed jwt")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return fmt.Errorf("decode jwt header: %w", err)
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return fmt.Errorf("parse jwt header: %w", err)
	}
	if hdr.Alg != "RS256" {
		return fmt.Errorf("unsupported jwt alg %q", hdr.Alg)
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("decode jwt claims: %w", err)
	}
	var claims jwtClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return fmt.Errorf("parse jwt claims: %w", err)
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("decode jwt sig: %w", err)
	}

	now := v.nowFn().Unix()
	if claims.Exp == 0 || now >= claims.Exp {
		return errors.New("jwt expired")
	}
	if claims.Nbf != 0 && now < claims.Nbf {
		return errors.New("jwt not yet valid")
	}
	if strings.TrimSuffix(claims.Iss, "/") != strings.TrimSuffix(v.TeamDomain, "/") {
		return fmt.Errorf("unexpected issuer %q", claims.Iss)
	}
	if !audContains(claims.Aud, v.Aud) {
		return errors.New("audience mismatch")
	}

	pubKey, err := v.getKey(hdr.Kid)
	if err != nil {
		return err
	}

	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sig); err != nil {
		return fmt.Errorf("signature verification failed: %w", err)
	}
	return nil
}

func audContains(raw json.RawMessage, expected string) bool {
	if len(raw) == 0 {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == expected
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		for _, item := range list {
			if item == expected {
				return true
			}
		}
	}
	return false
}

func (v *CFAccessVerifier) getKey(kid string) (*rsa.PublicKey, error) {
	v.mu.RLock()
	k, ok := v.keys[kid]
	stale := time.Since(v.fetchedAt) > 12*time.Hour
	v.mu.RUnlock()
	if ok && !stale {
		return k, nil
	}

	if err := v.refreshKeys(); err != nil {
		if ok {
			return k, nil
		}
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	k, ok = v.keys[kid]
	if !ok {
		return nil, fmt.Errorf("unknown jwt kid %q", kid)
	}
	return k, nil
}

func (v *CFAccessVerifier) refreshKeys() error {
	req, err := http.NewRequest(http.MethodGet, v.CertsURL, nil)
	if err != nil {
		return err
	}
	resp, body, err := Fetch(req.Context(), v.HTTPClient, req, 1<<20)
	if err != nil {
		return fmt.Errorf("fetch jwks: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch jwks status %d", resp.StatusCode)
	}
	var jwks jwksResponse
	if err := json.Unmarshal(body, &jwks); err != nil {
		return fmt.Errorf("parse jwks: %w", err)
	}
	parsed := make(map[string]*rsa.PublicKey, len(jwks.Keys))
	for _, item := range jwks.Keys {
		if item.Kty != "RSA" || item.N == "" || item.E == "" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(item.N)
		if err != nil {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(item.E)
		if err != nil {
			continue
		}
		n := new(big.Int).SetBytes(nb)
		e := int(new(big.Int).SetBytes(eb).Int64())
		if e <= 0 {
			continue
		}
		parsed[item.Kid] = &rsa.PublicKey{N: n, E: e}
	}
	if len(parsed) == 0 {
		return errors.New("jwks contained no valid RSA keys")
	}
	v.mu.Lock()
	v.keys = parsed
	v.fetchedAt = v.nowFn()
	v.mu.Unlock()
	return nil
}
