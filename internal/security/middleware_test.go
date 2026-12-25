package security

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSecurityHeadersAndCSRFGuard(t *testing.T) {
	h := SecurityHeaders(CSRFGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	// Cross-origin POST must fail.
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/libraries/scan", nil)
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing nosniff header")
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("missing referrer policy header")
	}

	// Cross-site Sec-Fetch-Site must fail.
	reqSFS := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/settings", nil)
	reqSFS.Host = "127.0.0.1:8787"
	reqSFS.Header.Set("Sec-Fetch-Site", "cross-site")
	recSFS := httptest.NewRecorder()
	h.ServeHTTP(recSFS, reqSFS)
	if recSFS.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site Sec-Fetch-Site, got %d", recSFS.Code)
	}

	// Origin: null must fail.
	reqNull := httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:8787/api/books/1", nil)
	reqNull.Host = "127.0.0.1:8787"
	reqNull.Header.Set("Origin", "null")
	recNull := httptest.NewRecorder()
	h.ServeHTTP(recNull, reqNull)
	if recNull.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for null origin, got %d", recNull.Code)
	}

	// Same-origin POST passes.
	reqOK := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/libraries/scan", nil)
	reqOK.Host = "127.0.0.1:8787"
	reqOK.Header.Set("Origin", "http://127.0.0.1:8787")
	reqOK.Header.Set("Sec-Fetch-Site", "same-origin")
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for same-origin POST, got %d", recOK.Code)
	}
}

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid, "typ": "JWT"})
	clmJSON, _ := json.Marshal(claims)
	p0 := base64.RawURLEncoding.EncodeToString(hdrJSON)
	p1 := base64.RawURLEncoding.EncodeToString(clmJSON)
	digest := sha256.Sum256([]byte(p0 + "." + p1))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return p0 + "." + p1 + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCFAccessAuth(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks := jwksResponse{
		Keys: []jwkKey{
			{
				Kid: "test-kid-1",
				Kty: "RSA",
				Alg: "RS256",
				N:   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
				E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
			},
		},
	}
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	defer jwksSrv.Close()

	verifier := NewCFAccessVerifier("myteam", "expected-aud-123", NewUnsafeTestClient(5*time.Second))
	verifier.TeamDomain = jwksSrv.URL
	verifier.CertsURL = jwksSrv.URL + "/cdn-cgi/access/certs"

	protected := verifier.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Missing token -> 401.
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/books", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing token, got %d", rec.Code)
	}

	// Wrong aud -> 403.
	badAud := signTestJWT(t, priv, "test-kid-1", map[string]any{
		"iss": jwksSrv.URL,
		"aud": []string{"wrong-aud"},
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	reqBadAud := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqBadAud.Header.Set("Cf-Access-Jwt-Assertion", badAud)
	recBadAud := httptest.NewRecorder()
	protected.ServeHTTP(recBadAud, reqBadAud)
	if recBadAud.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad aud, got %d", recBadAud.Code)
	}

	// Expired -> 403.
	expired := signTestJWT(t, priv, "test-kid-1", map[string]any{
		"iss": jwksSrv.URL,
		"aud": []string{"expected-aud-123"},
		"exp": time.Now().Add(-time.Minute).Unix(),
	})
	reqExp := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqExp.Header.Set("Cf-Access-Jwt-Assertion", expired)
	recExp := httptest.NewRecorder()
	protected.ServeHTTP(recExp, reqExp)
	if recExp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for expired token, got %d", recExp.Code)
	}

	// Valid via header -> 200.
	valid := signTestJWT(t, priv, "test-kid-1", map[string]any{
		"iss": jwksSrv.URL,
		"aud": []string{"expected-aud-123"},
		"exp": time.Now().Add(time.Hour).Unix(),
		"sub": "gavin",
	})
	reqOK := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqOK.Header.Set("Cf-Access-Jwt-Assertion", valid)
	recOK := httptest.NewRecorder()
	protected.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid JWT header, got %d", recOK.Code)
	}

	// Valid via cookie -> 200.
	reqCookie := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	reqCookie.AddCookie(&http.Cookie{Name: "CF_Authorization", Value: valid})
	recCookie := httptest.NewRecorder()
	protected.ServeHTTP(recCookie, reqCookie)
	if recCookie.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid JWT cookie, got %d", recCookie.Code)
	}
}
