package epub

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var tinyPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
	0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
	0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
	0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

func buildTestEPUB(t *testing.T, epub3 bool) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}

	add("mimetype", []byte("application/epub+zip"))
	add("META-INF/container.xml", []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`))
	add("OEBPS/images/cover.png", tinyPNG)
	add("OEBPS/images/pic.png", tinyPNG)
	// Include Zip Slip attempt entry.
	add("../evil.txt", []byte("should be ignored"))

	ch1 := `<html><head><title>Ch1</title></head><body>
<h1>第一章 山河</h1>
<p>你好世界，欢迎阅读！</p>
<script>alert('xss')</script>
<img src="images/pic.png" alt="插图" onerror="alert(1)"/>
<img src="http://evil.example/track.png" alt="tracker"/>
<a href="ch2.xhtml#sec1">前往第二章</a>
<a href="javascript:alert(1)">badlink</a>
</body></html>`
	ch2 := `<html><body><h1>第二章 烟雨</h1><p id="sec1">细雨蒙蒙。</p></body></html>`
	add("OEBPS/ch1.xhtml", []byte(ch1))
	add("OEBPS/ch2.xhtml", []byte(ch2))

	if epub3 {
		add("OEBPS/nav.xhtml", []byte(`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<body><nav epub:type="toc"><ol>
<li><a href="ch1.xhtml">第一章 山河（目录）</a></li>
<li><a href="ch2.xhtml#sec1">第二章 烟雨（目录）</a></li>
</ol></nav></body></html>`))
		add("OEBPS/content.opf", []byte(`<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title>测试EPUB3</dc:title><dc:creator>作者甲</dc:creator><dc:description>简介内容</dc:description>
</metadata>
<manifest>
  <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
  <item id="cov" href="images/cover.png" media-type="image/png" properties="cover-image"/>
  <item id="pic" href="images/pic.png" media-type="image/png"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="c2" href="ch2.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine><itemref idref="c1"/><itemref idref="c2"/></spine>
</package>`))
	} else {
		add("OEBPS/toc.ncx", []byte(`<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
<navMap>
  <navPoint id="p1" playOrder="1"><navLabel><text>第一章 山河</text></navLabel><content src="ch1.xhtml"/></navPoint>
  <navPoint id="p2" playOrder="2"><navLabel><text>第二章 烟雨</text></navLabel><content src="ch2.xhtml#sec1"/></navPoint>
</navMap></ncx>`))
		add("OEBPS/content.opf", []byte(`<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:title>测试EPUB2</dc:title><dc:creator>作者乙</dc:creator>
  <meta name="cover" content="cov"/>
</metadata>
<manifest>
  <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
  <item id="cov" href="images/cover.png" media-type="image/png"/>
  <item id="pic" href="images/pic.png" media-type="image/png"/>
  <item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
  <item id="c2" href="ch2.xhtml" media-type="application/xhtml+xml"/>
</manifest>
<spine toc="ncx"><itemref idref="c1"/><itemref idref="c2"/></spine>
</package>`))
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "test.epub")
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParseAndSanitizeEPUB(t *testing.T) {
	for _, isV3 := range []bool{false, true} {
		label := "epub2"
		if isV3 {
			label = "epub3"
		}
		t.Run(label, func(t *testing.T) {
			path := buildTestEPUB(t, isV3)
			coversDir := t.TempDir()
			parsed, err := Parse(path, coversDir, "book1")
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if parsed.CoverPath == "" {
				t.Errorf("expected cover image extracted")
			}
			if len(parsed.Chapters) != 2 {
				t.Fatalf("expected 2 chapters, got %d", len(parsed.Chapters))
			}

			htmlOut, plain, err := ReadChapterHTML(path, parsed.Chapters[0].Href, 42)
			if err != nil {
				t.Fatalf("ReadChapterHTML: %v", err)
			}
			if strings.Contains(htmlOut, "<script") || strings.Contains(htmlOut, "alert(") {
				t.Errorf("script/onerror not stripped: %s", htmlOut)
			}
			if strings.Contains(htmlOut, "evil.example") {
				t.Errorf("external tracker image not stripped: %s", htmlOut)
			}
			if strings.Contains(htmlOut, "javascript:") {
				t.Errorf("javascript href not stripped: %s", htmlOut)
			}
			if !strings.Contains(htmlOut, "/api/books/42/epub/asset/OEBPS/images/pic.png") {
				t.Errorf("local image not rewritten: %s", htmlOut)
			}
			if !strings.Contains(htmlOut, `data-epub-href="OEBPS/ch2.xhtml#sec1"`) {
				t.Errorf("internal link not rewritten: %s", htmlOut)
			}
			if !strings.Contains(plain, "欢迎阅读") {
				t.Errorf("plain text missing content: %s", plain)
			}

			// Zip Slip must be blocked.
			if _, _, err := ReadAsset(path, "../evil.txt"); err == nil {
				t.Errorf("expected Zip Slip path rejected")
			}
			data, ct, err := ReadAsset(path, "OEBPS/images/pic.png")
			if err != nil || ct != "image/png" || len(data) != len(tinyPNG) {
				t.Errorf("ReadAsset failed: len=%d ct=%s err=%v", len(data), ct, err)
			}

			hits, err := SearchInEPUB(path, parsed.Chapters, "细雨", 10)
			if err != nil || len(hits) != 1 || hits[0].ChapterIndex != 1 {
				t.Errorf("SearchInEPUB unexpected hits=%+v err=%v", hits, err)
			}
		})
	}
}
