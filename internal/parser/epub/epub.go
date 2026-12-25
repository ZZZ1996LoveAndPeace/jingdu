package epub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const (
	maxXMLBytes   = 5 << 20
	maxAssetBytes = 15 << 20
	maxCoverBytes = 10 << 20
)

// ChapterMeta holds indexed EPUB spine chapter metadata.
type ChapterMeta struct {
	Title    string
	Depth    int
	Href     string
	Fragment string
}

// ParsedEPUB holds metadata, optional extracted cover path, and chapters.
type ParsedEPUB struct {
	Title     string
	Author    string
	Intro     string
	Language  string
	CoverPath string
	Chapters  []ChapterMeta
}

// SearchHit describes a matching text snippet inside an EPUB chapter.
type SearchHit struct {
	ChapterIndex   int    `json:"chapter_index"`
	ChapterTitle   string `json:"chapter_title"`
	ParagraphIndex int    `json:"paragraph_index"`
	Snippet        string `json:"snippet"`
}

func safeZipEntries(zr *zip.ReadCloser) map[string]*zip.File {
	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasPrefix(name, "/") {
			continue
		}
		clean := path.Clean(name)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(name, "\x00") {
			continue
		}
		entries[clean] = f
	}
	return entries
}

func readZipFile(entries map[string]*zip.File, target string, maxBytes int64) ([]byte, error) {
	clean := path.Clean(strings.ReplaceAll(target, "\\", "/"))
	clean = strings.TrimPrefix(clean, "/")
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, fmt.Errorf("invalid zip path %q", target)
	}
	f, ok := entries[clean]
	if !ok {
		// Fallback URL-unescaped lookup.
		if unesc, err := url.PathUnescape(clean); err == nil {
			f, ok = entries[path.Clean(unesc)]
		}
	}
	if !ok {
		return nil, os.ErrNotExist
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("zip entry %q exceeds size limit (%d bytes)", clean, maxBytes)
	}
	return data, nil
}

type containerXML struct {
	Rootfiles []struct {
		FullPath string `xml:"full-path,attr"`
	} `xml:"rootfiles>rootfile"`
}

type opfPackage struct {
	Metadata struct {
		Titles       []string `xml:"title"`
		Creators     []string `xml:"creator"`
		Descriptions []string `xml:"description"`
		Languages    []string `xml:"language"`
		Metas        []struct {
			Name    string `xml:"name,attr"`
			Content string `xml:"content,attr"`
		} `xml:"meta"`
	} `xml:"metadata"`
	Manifest struct {
		Items []opfItem `xml:"item"`
	} `xml:"manifest"`
	Spine struct {
		Toc      string `xml:"toc,attr"`
		Itemrefs []struct {
			IDRef  string `xml:"idref,attr"`
			Linear string `xml:"linear,attr"`
		} `xml:"itemref"`
	} `xml:"spine"`
}

type opfItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	MediaType  string `xml:"media-type,attr"`
	Properties string `xml:"properties,attr"`
}

type ncxDoc struct {
	NavMap struct {
		Points []ncxNavPoint `xml:"navPoint"`
	} `xml:"navMap"`
}

type ncxNavPoint struct {
	Label struct {
		Text string `xml:"text"`
	} `xml:"navLabel"`
	Content struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Children []ncxNavPoint `xml:"navPoint"`
}

type tocEntry struct {
	title    string
	href     string
	fragment string
	depth    int
}

// Parse reads an EPUB2/EPUB3 archive, extracts metadata, cover image, and chapter index.
func Parse(filePath, coverDestDir, bookKey string) (*ParsedEPUB, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, fmt.Errorf("open epub zip: %w", err)
	}
	defer zr.Close()

	entries := safeZipEntries(zr)
	containerRaw, err := readZipFile(entries, "META-INF/container.xml", maxXMLBytes)
	if err != nil {
		return nil, fmt.Errorf("read container.xml: %w", err)
	}
	var container containerXML
	if err := xml.Unmarshal(containerRaw, &container); err != nil {
		return nil, fmt.Errorf("parse container.xml: %w", err)
	}
	if len(container.Rootfiles) == 0 || container.Rootfiles[0].FullPath == "" {
		return nil, errors.New("container.xml missing rootfile")
	}

	opfPath := path.Clean(strings.ReplaceAll(container.Rootfiles[0].FullPath, "\\", "/"))
	opfDir := path.Dir(opfPath)
	opfRaw, err := readZipFile(entries, opfPath, maxXMLBytes)
	if err != nil {
		return nil, fmt.Errorf("read opf %q: %w", opfPath, err)
	}

	var pkg opfPackage
	if err := xml.Unmarshal(opfRaw, &pkg); err != nil {
		return nil, fmt.Errorf("parse opf: %w", err)
	}

	res := &ParsedEPUB{}
	if len(pkg.Metadata.Titles) > 0 {
		res.Title = strings.TrimSpace(pkg.Metadata.Titles[0])
	}
	if res.Title == "" {
		res.Title = strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	}
	if len(pkg.Metadata.Creators) > 0 {
		creators := make([]string, 0, len(pkg.Metadata.Creators))
		for _, c := range pkg.Metadata.Creators {
			c = strings.TrimSpace(c)
			if c != "" {
				creators = append(creators, c)
			}
		}
		res.Author = strings.Join(creators, " / ")
	}
	if len(pkg.Metadata.Descriptions) > 0 {
		res.Intro = stripHTMLTags(strings.TrimSpace(pkg.Metadata.Descriptions[0]))
	}
	if len(pkg.Metadata.Languages) > 0 {
		res.Language = strings.TrimSpace(pkg.Metadata.Languages[0])
	}

	manifest := make(map[string]opfItem, len(pkg.Manifest.Items))
	var navItem, ncxItem, coverItem *opfItem
	coverMetaID := ""
	for _, m := range pkg.Metadata.Metas {
		if strings.EqualFold(m.Name, "cover") && m.Content != "" {
			coverMetaID = m.Content
		}
	}
	for i := range pkg.Manifest.Items {
		it := &pkg.Manifest.Items[i]
		resolved := resolveZipPath(opfDir, it.Href)
		if resolved == "" {
			continue
		}
		it.Href = resolved
		manifest[it.ID] = *it

		props := strings.Fields(strings.ToLower(it.Properties))
		for _, p := range props {
			if p == "nav" && navItem == nil {
				cp := *it
				navItem = &cp
			}
			if p == "cover-image" && coverItem == nil {
				cp := *it
				coverItem = &cp
			}
		}
		if strings.EqualFold(it.MediaType, "application/x-dtbncx+xml") && ncxItem == nil {
			cp := *it
			ncxItem = &cp
		}
	}
	if ncxItem == nil && pkg.Spine.Toc != "" {
		if it, ok := manifest[pkg.Spine.Toc]; ok {
			cp := it
			ncxItem = &cp
		}
	}
	if coverItem == nil && coverMetaID != "" {
		if it, ok := manifest[coverMetaID]; ok && strings.HasPrefix(strings.ToLower(it.MediaType), "image/") {
			cp := it
			coverItem = &cp
		}
	}
	if coverItem == nil {
		for _, it := range manifest {
			if strings.HasPrefix(strings.ToLower(it.MediaType), "image/") && strings.Contains(strings.ToLower(it.ID+" "+it.Href), "cover") {
				cp := it
				coverItem = &cp
				break
			}
		}
	}

	// Extract cover image safely.
	if coverItem != nil && coverDestDir != "" && bookKey != "" {
		if imgData, err := readZipFile(entries, coverItem.Href, maxCoverBytes); err == nil && len(imgData) > 0 {
			ext := imageExt(coverItem.MediaType, coverItem.Href)
			if ext != "" && ext != ".svg" {
				if err := os.MkdirAll(coverDestDir, 0o755); err == nil {
					dst := filepath.Join(coverDestDir, bookKey+ext)
					if err := os.WriteFile(dst, imgData, 0o644); err == nil {
						res.CoverPath = dst
					}
				}
			}
		}
	}

	// Parse TOC (prefer EPUB3 nav.xhtml, fallback EPUB2 toc.ncx).
	var toc []tocEntry
	if navItem != nil {
		if raw, err := readZipFile(entries, navItem.Href, maxXMLBytes); err == nil {
			toc = parseEPUB3Nav(raw, path.Dir(navItem.Href))
		}
	}
	if len(toc) == 0 && ncxItem != nil {
		if raw, err := readZipFile(entries, ncxItem.Href, maxXMLBytes); err == nil {
			toc = parseNCX(raw, path.Dir(ncxItem.Href))
		}
	}

	// Build chapters from TOC matched with spine order.
	tocByHref := make(map[string]tocEntry, len(toc))
	for _, te := range toc {
		if _, exists := tocByHref[te.href]; !exists {
			tocByHref[te.href] = te
		}
	}

	spineChapters := make([]ChapterMeta, 0, len(pkg.Spine.Itemrefs))
	for i, ref := range pkg.Spine.Itemrefs {
		it, ok := manifest[ref.IDRef]
		if !ok {
			continue
		}
		title := ""
		depth := 0
		frag := ""
		if te, ok := tocByHref[it.Href]; ok {
			title = te.title
			depth = te.depth
			frag = te.fragment
		}
		if title == "" {
			if raw, err := readZipFile(entries, it.Href, 512<<10); err == nil {
				title = extractChapterTitle(raw)
			}
		}
		if title == "" {
			title = fmt.Sprintf("第 %d 章", i+1)
		}
		spineChapters = append(spineChapters, ChapterMeta{
			Title:    title,
			Depth:    depth,
			Href:     it.Href,
			Fragment: frag,
		})
	}
	res.Chapters = spineChapters
	return res, nil
}

func parseEPUB3Nav(raw []byte, navDir string) []tocEntry {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	var navNode *html.Node
	var findNav func(*html.Node)
	findNav = func(n *html.Node) {
		if navNode != nil {
			return
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "nav") {
			t := strings.ToLower(getAttr(n, "epub:type") + " " + getAttr(n, "type") + " " + getAttr(n, "role"))
			if strings.Contains(t, "toc") || navNode == nil {
				if strings.Contains(t, "toc") {
					navNode = n
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findNav(c)
		}
	}
	findNav(doc)
	if navNode == nil {
		navNode = findElement(doc, "nav")
	}
	if navNode == nil {
		return nil
	}

	var out []tocEntry
	var walkList func(n *html.Node, depth int)
	walkList = func(n *html.Node, depth int) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			switch strings.ToLower(c.Data) {
			case "ol", "ul":
				walkList(c, depth)
			case "li":
				var aNode *html.Node
				for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
					if ch.Type == html.ElementNode && strings.EqualFold(ch.Data, "a") {
						aNode = ch
						break
					}
				}
				if aNode != nil {
					rawHref := getAttr(aNode, "href")
					resolved := resolveZipPath(navDir, rawHref)
					if resolved != "" {
						href, frag, _ := strings.Cut(resolved, "#")
						title := strings.TrimSpace(nodeText(aNode))
						if title != "" {
							out = append(out, tocEntry{title: title, href: href, fragment: frag, depth: depth})
						}
					}
				}
				for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
					if ch.Type == html.ElementNode && (strings.EqualFold(ch.Data, "ol") || strings.EqualFold(ch.Data, "ul")) {
						walkList(ch, depth+1)
					}
				}
			}
		}
	}
	walkList(navNode, 0)
	return out
}

func parseNCX(raw []byte, ncxDir string) []tocEntry {
	var doc ncxDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	var out []tocEntry
	var walk func(points []ncxNavPoint, depth int)
	walk = func(points []ncxNavPoint, depth int) {
		for _, pt := range points {
			resolved := resolveZipPath(ncxDir, pt.Content.Src)
			if resolved != "" {
				href, frag, _ := strings.Cut(resolved, "#")
				title := strings.TrimSpace(pt.Label.Text)
				if title != "" {
					out = append(out, tocEntry{title: title, href: href, fragment: frag, depth: depth})
				}
			}
			if len(pt.Children) > 0 {
				walk(pt.Children, depth+1)
			}
		}
	}
	walk(doc.NavMap.Points, 0)
	return out
}

func extractChapterTitle(raw []byte) string {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	for _, tag := range []string{"h1", "h2", "title"} {
		if n := findElement(doc, tag); n != nil {
			t := strings.TrimSpace(nodeText(n))
			if t != "" && utf8.RuneCountInString(t) <= 64 {
				return t
			}
		}
	}
	return ""
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func stripHTMLTags(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	doc, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return s
	}
	return strings.TrimSpace(nodeText(doc))
}

func imageExt(mediaType, href string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	}
	ext := strings.ToLower(path.Ext(href))
	switch ext {
	case ".jpg", ".jpeg":
		return ".jpg"
	case ".png", ".gif", ".webp":
		return ext
	}
	return ""
}

// ReadChapterHTML reads an EPUB chapter, sanitizes its HTML, rewrites local assets, and extracts plain text.
func ReadChapterHTML(filePath, chapterHref string, bookID int64) (string, string, error) {
	return ReadChapterHTMLWithPrefix(filePath, chapterHref, bookID, "")
}

// ReadChapterHTMLWithPrefix is like ReadChapterHTML but prepends apiPrefix (e.g. "/app/jingdu") to asset URLs.
func ReadChapterHTMLWithPrefix(filePath, chapterHref string, bookID int64, apiPrefix string) (string, string, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return "", "", err
	}
	defer zr.Close()
	entries := safeZipEntries(zr)
	raw, err := readZipFile(entries, chapterHref, maxAssetBytes)
	if err != nil {
		return "", "", err
	}
	return sanitizeChapterHTML(raw, chapterHref, bookID, apiPrefix)
}

// ReadAsset safely reads an embedded image or safe asset from the EPUB archive.
func ReadAsset(filePath, assetPath string) ([]byte, string, error) {
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, "", err
	}
	defer zr.Close()
	entries := safeZipEntries(zr)
	data, err := readZipFile(entries, assetPath, maxAssetBytes)
	if err != nil {
		return nil, "", err
	}
	ext := strings.ToLower(path.Ext(assetPath))
	// Reject executable / HTML / SVG assets via proxy to prevent active content injection.
	switch ext {
	case ".png":
		return data, "image/png", nil
	case ".jpg", ".jpeg":
		return data, "image/jpeg", nil
	case ".gif":
		return data, "image/gif", nil
	case ".webp":
		return data, "image/webp", nil
	case ".bmp":
		return data, "image/bmp", nil
	case ".avif":
		return data, "image/avif", nil
	case ".woff2":
		return data, "font/woff2", nil
	case ".woff":
		return data, "font/woff", nil
	case ".ttf":
		return data, "font/ttf", nil
	case ".otf":
		return data, "font/otf", nil
	default:
		ct := mime.TypeByExtension(ext)
		if strings.HasPrefix(ct, "image/") && ct != "image/svg+xml" {
			return data, ct, nil
		}
		return nil, "", fmt.Errorf("disallowed asset type %q", ext)
	}
}

// SearchInEPUB searches spine chapters for query matches.
func SearchInEPUB(filePath string, chapters []ChapterMeta, query string, maxResults int) ([]SearchHit, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return []SearchHit{}, nil
	}
	if maxResults <= 0 {
		maxResults = 50
	}
	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	entries := safeZipEntries(zr)
	hits := make([]SearchHit, 0)

	for i, ch := range chapters {
		if strings.Contains(strings.ToLower(ch.Title), q) {
			hits = append(hits, SearchHit{ChapterIndex: i, ChapterTitle: ch.Title, ParagraphIndex: 0, Snippet: ch.Title})
			if len(hits) >= maxResults {
				return hits, nil
			}
		}
		raw, err := readZipFile(entries, ch.Href, maxAssetBytes)
		if err != nil {
			continue
		}
		_, plain, err := sanitizeChapterHTML(raw, ch.Href, 0, "")
		if err != nil {
			continue
		}
		low := strings.ToLower(plain)
		if pos := strings.Index(low, q); pos >= 0 {
			rs := []rune(plain)
			rpos := utf8.RuneCountInString(plain[:min(pos, len(plain))])
			rend := rpos + utf8.RuneCountInString(q)
			from := max(0, rpos-32)
			to := min(len(rs), rend+32)
			hits = append(hits, SearchHit{
				ChapterIndex:   i,
				ChapterTitle:   ch.Title,
				ParagraphIndex: 0,
				Snippet:        string(rs[from:to]),
			})
			if len(hits) >= maxResults {
				return hits, nil
			}
		}
	}
	return hits, nil
}
