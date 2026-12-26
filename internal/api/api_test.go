package api

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reader-tool/internal/config"
	"reader-tool/internal/library"
	"reader-tool/internal/security"
	"reader-tool/internal/store"
)

func createTinyEPUB(t *testing.T, dst string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		f, _ := zw.Create(name)
		_, _ = f.Write([]byte(content))
	}
	add("mimetype", "application/epub+zip")
	add("META-INF/container.xml", `<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	add("content.opf", `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>API测试EPUB</dc:title><dc:creator>测者</dc:creator></metadata><manifest><item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`)
	add("ch1.xhtml", `<html><body><h1>第一章</h1><p>EPUB正文内容。</p><script>alert(1)</script><img src="http://evil.example/x.png"></body></html>`)
	_ = zw.Close()
	if err := os.WriteFile(dst, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAPILifecycleAndSecurity(t *testing.T) {
	tmp := t.TempDir()
	libDir := filepath.Join(tmp, "library")
	dataDir := filepath.Join(tmp, "data")
	_ = os.MkdirAll(libDir, 0o755)
	_ = os.WriteFile(filepath.Join(libDir, "测试小说.txt"), []byte("第一章 启程\n你好，自研阅读器！\n\n第二章 风起\n长风破浪。\n"), 0o644)
	createTinyEPUB(t, filepath.Join(libDir, "sample.epub"))

	st, err := store.Open(filepath.Join(dataDir, "reader.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := config.Default()
	cfg.DataDir = dataDir
	cfg.LibraryDirs = []string{libDir}
	_, _ = st.EnsureLibraryRoot(t.Context(), "lib", libDir)

	sc := library.NewScanner(st, filepath.Join(dataDir, "covers"), nil)
	srv, err := NewServer(cfg, st, sc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// 1. Health OK.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Sync library scan.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/libraries/scan?sync=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scan code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. List books -> 2 books.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/books", nil))
	var listResp struct {
		Books []store.Book `json:"books"`
		Total int          `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.Total != 2 {
		t.Fatalf("expected 2 books, got %d (%s)", listResp.Total, rec.Body.String())
	}

	var txtID, epubID int64
	for _, b := range listResp.Books {
		if b.Format == "txt" {
			txtID = b.ID
		} else if b.Format == "epub" {
			epubID = b.ID
		}
	}

	// 4. Read TXT chapter 0 (including gzip compression verification).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/books/%d/chapters/0", txtID), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "自研阅读器") {
		t.Fatalf("txt chapter failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	gzReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/books/%d/chapters/0", txtID), nil)
	gzReq.Header.Set("Accept-Encoding", "gzip")
	gzRec := httptest.NewRecorder()
	h.ServeHTTP(gzRec, gzReq)
	if gzRec.Code != http.StatusOK || gzRec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip chapter response, code=%d enc=%q", gzRec.Code, gzRec.Header().Get("Content-Encoding"))
	}
	gzr, err := gzip.NewReader(gzRec.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	gzPlain, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil || !strings.Contains(string(gzPlain), "自研阅读器") {
		t.Fatalf("gzip body mismatch: %q err=%v", string(gzPlain), err)
	}

	// 5. Read EPUB chapter 0 (sanitized).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/books/%d/chapters/0", epubID), nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "<script") || strings.Contains(rec.Body.String(), "evil.example") {
		t.Fatalf("epub sanitization failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Progress PUT & GET.
	putReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/books/%d/progress", txtID), strings.NewReader(`{"chapter_index":1,"paragraph_index":0,"percent":75,"chapter_title":"第二章 风起"}`))
	putReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, putReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("put progress code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/books/%d/progress", txtID), nil))
	if !strings.Contains(rec.Body.String(), `"chapter_index":1`) {
		t.Fatalf("get progress mismatch: %s", rec.Body.String())
	}

	// 7. Settings PUT & GET.
	setReq := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"theme":"dark","fontSize":20}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, setReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("put settings code=%d", rec.Code)
	}

	// 8. Font upload validation & storage.
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("file", "myfont.woff2")
	_, _ = fw.Write([]byte("wOF2dummyfontbytes0123456789"))
	_ = mw.WriteField("name", "测试字体")
	_ = mw.Close()
	fReq := httptest.NewRequest(http.MethodPost, "/api/fonts", &mpBuf)
	fReq.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, fReq)
	if rec.Code != http.StatusCreated {
		t.Fatalf("font upload code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Reject fake font.
	var badBuf bytes.Buffer
	bmw := multipart.NewWriter(&badBuf)
	bfw, _ := bmw.CreateFormFile("file", "evil.woff2")
	_, _ = bfw.Write([]byte("<html>not a font</html>"))
	_ = bmw.Close()
	bfReq := httptest.NewRequest(http.MethodPost, "/api/fonts", &badBuf)
	bfReq.Header.Set("Content-Type", bmw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, bfReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for fake font, got %d", rec.Code)
	}

	// 9. CSRF blocked.
	csrfReq := httptest.NewRequest(http.MethodPost, "/api/libraries/scan", nil)
	csrfReq.Host = "127.0.0.1:8787"
	csrfReq.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, csrfReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF block, got %d", rec.Code)
	}

	// 10. SSRF blocked on image proxy & source URL import.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/proxy/image?url=http://127.0.0.1:8787/api/health", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SSRF block on image proxy, got %d body=%s", rec.Code, rec.Body.String())
	}
	impReq := httptest.NewRequest(http.MethodPost, "/api/sources/import", strings.NewReader(`{"url":"http://169.254.169.254/latest/meta-data/"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, impReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 SSRF block on source url import, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 11. Book source JSON import (JS source now supported + WebView/browser gate unsupported).
	srcJSON := `{"json": "[{\"bookSourceUrl\":\"https://clean.example\",\"bookSourceName\":\"JS源\",\"searchUrl\":\"@js:baseUrl+'/s?q={{key}}'\",\"ruleSearch\":{\"bookList\":\"li\",\"name\":\"a@text\",\"bookUrl\":\"a@href\"}},{\"bookSourceUrl\":\"https://wv.example\",\"bookSourceName\":\"WV源\",\"searchUrl\":\"/s?q={{key}},{\\\"webView\\\":true}\"}]"}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sources/import", strings.NewReader(srcJSON)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unsupported":1`) {
		t.Fatalf("source import unexpected: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 12. Optional Cloudflare Access JWT enforcement.
	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	jwks := map[string]any{
		"keys": []map[string]string{{
			"kid": "k1", "kty": "RSA", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
		}},
	}
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	defer jwksSrv.Close()

	verifier := security.NewCFAccessVerifier("team", "aud-xyz", security.NewUnsafeTestClient(5*time.Second))
	verifier.TeamDomain = jwksSrv.URL
	verifier.CertsURL = jwksSrv.URL
	srv.SetCFAccessVerifier(verifier)
	hCF := srv.Handler()

	rec = httptest.NewRecorder()
	hCF.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/books", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without CF JWT, got %d", rec.Code)
	}

	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1"})
	clm, _ := json.Marshal(map[string]any{"iss": jwksSrv.URL, "aud": []string{"aud-xyz"}, "exp": time.Now().Add(time.Hour).Unix()})
	p0 := base64.RawURLEncoding.EncodeToString(hdr)
	p1 := base64.RawURLEncoding.EncodeToString(clm)
	sum := sha256.Sum256([]byte(p0 + "." + p1))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	tok := p0 + "." + p1 + "." + base64.RawURLEncoding.EncodeToString(sig)

	authReq := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	authReq.Header.Set("Cf-Access-Jwt-Assertion", tok)
	rec = httptest.NewRecorder()
	hCF.ServeHTTP(rec, authReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid CF JWT, got %d (%s)", rec.Code, rec.Body.String())
	}
	_ = io.Discard
}

func TestRecentFilterAndCleanupTrial(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Config{DataDir: dir}
	sc := library.NewScanner(st, filepath.Join(dir, "covers"), nil)
	srv, err := NewServer(cfg, st, sc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	ctx := t.Context()

	// Seed: 1 local unread, 1 online trial (in_shelf=false, read), 1 online shelved (in_shelf=true).
	root, err := st.EnsureLibraryRoot(ctx, "TestLib", dir)
	if err != nil {
		t.Fatal(err)
	}
	localID, err := st.UpsertLocalBookWithChapters(ctx, store.Book{
		Title: "LocalBook", Kind: "local", Format: "txt", RootID: &root.ID, RelPath: "a.txt", ContentHash: "h1", InShelf: false,
	}, []store.Chapter{{Title: "Ch1"}})
	if err != nil {
		t.Fatal(err)
	}
	srcRec, _, err := st.UpsertBookSource(ctx, store.BookSourceRecord{
		SourceURL: "https://src.example", Name: "TestSrc", Supported: true, Enabled: true, RawJSON: `{}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	trialID, err := st.UpsertOnlineBook(ctx, store.Book{
		SourceID: &srcRec.ID, BookURL: "https://src.example/trial", Title: "TrialBook", Format: "online", InShelf: false,
	}, []store.Chapter{{Title: "Ch1"}})
	if err != nil {
		t.Fatal(err)
	}
	shelfID, err := st.UpsertOnlineBook(ctx, store.Book{
		SourceID: &srcRec.ID, BookURL: "https://src.example/shelf", Title: "ShelfBook", Format: "online", InShelf: true,
	}, []store.Chapter{{Title: "Ch1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SaveProgress(ctx, store.ReadingProgress{
		BookID: trialID, ChapterIndex: 0, Percent: 10, UpdatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	// GET /api/books?read=1 should return only TrialBook.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/books?read=1", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"TrialBook"`) || strings.Contains(rec.Body.String(), `"LocalBook"`) {
		t.Fatalf("read=1 filter mismatch: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/books/cleanup-trial should delete ONLY TrialBook.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/books/cleanup-trial", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":1`) {
		t.Fatalf("cleanup-trial unexpected: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := st.GetBook(ctx, trialID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected trial book deleted, got err=%v", err)
	}
	if _, err := st.GetBook(ctx, localID); err != nil {
		t.Fatalf("local book must remain, got err=%v", err)
	}
	if _, err := st.GetBook(ctx, shelfID); err != nil {
		t.Fatalf("shelved online book must remain, got err=%v", err)
	}
}
