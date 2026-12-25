package epub

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
)

var droppedElements = map[string]bool{
	"script":   true,
	"style":    true,
	"iframe":   true,
	"object":   true,
	"embed":    true,
	"form":     true,
	"input":    true,
	"button":   true,
	"textarea": true,
	"select":   true,
	"link":     true,
	"meta":     true,
	"base":     true,
	"noscript": true,
	"template": true,
}

var allowedTags = map[string]bool{
	"div": true, "p": true, "br": true, "hr": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"span": true, "em": true, "strong": true, "b": true, "i": true, "u": true, "s": true,
	"sub": true, "sup": true, "small": true, "mark": true, "cite": true, "q": true,
	"blockquote": true, "pre": true, "code": true,
	"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true,
	"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true, "th": true, "td": true,
	"figure": true, "figcaption": true, "caption": true,
	"img": true, "a": true, "section": true, "article": true, "aside": true, "header": true, "footer": true,
	"ruby": true, "rt": true, "rp": true, "svg": true, "image": true, "g": true,
}

var blockAnchorTags = map[string]bool{
	"p": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"blockquote": true, "li": true, "figure": true, "pre": true,
}

// sanitizeChapterHTML parses XHTML/HTML bytes, strips scripts/styles/external trackers,
// rewrites local image/internal links, and assigns sequential data-p paragraph anchors.
func sanitizeChapterHTML(raw []byte, chapterZipPath string, bookID int64, apiPrefix string) (string, string, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return "", "", err
	}
	root := findElement(doc, "body")
	if root == nil {
		root = doc
	}
	chapterDir := path.Dir(chapterZipPath)
	pIdx := 0
	var textBuf strings.Builder
	var outBuf strings.Builder

	var walk func(n *html.Node, insideDrop bool)
	walk = func(n *html.Node, insideDrop bool) {
		if insideDrop {
			return
		}
		switch n.Type {
		case html.TextNode:
			txt := n.Data
			if strings.TrimSpace(txt) != "" {
				textBuf.WriteString(txt)
				textBuf.WriteByte(' ')
			}
			outBuf.WriteString(html.EscapeString(txt))
		case html.ElementNode:
			tag := strings.ToLower(n.Data)
			if droppedElements[tag] {
				return
			}
			if !allowedTags[tag] {
				// Unwrap unknown container tags (keep safe text/children).
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c, false)
				}
				return
			}

			// Handle img/image safely: drop external URLs and SVG data URIs.
			if tag == "img" || tag == "image" {
				src := getAttr(n, "src")
				if src == "" {
					src = getAttr(n, "href")
				}
				if src == "" {
					src = getAttr(n, "xlink:href")
				}
				rewritten := rewriteAssetURL(src, chapterDir, bookID, apiPrefix)
				if rewritten == "" {
					return
				}
				if tag == "image" {
					// Render SVG image cleanly as standard img if safe.
					outBuf.WriteString(`<img src="`)
					outBuf.WriteString(html.EscapeString(rewritten))
					outBuf.WriteString(`" loading="lazy" alt="">`)
					return
				}
				alt := getAttr(n, "alt")
				outBuf.WriteString(`<img src="`)
				outBuf.WriteString(html.EscapeString(rewritten))
				outBuf.WriteString(`" alt="`)
				outBuf.WriteString(html.EscapeString(alt))
				outBuf.WriteString(`" loading="lazy">`)
				return
			}

			// Build safe attributes.
			var attrs []string
			if blockAnchorTags[tag] {
				attrs = append(attrs, fmt.Sprintf(`data-p="%d"`, pIdx))
				pIdx++
			}
			if id := strings.TrimSpace(getAttr(n, "id")); id != "" {
				attrs = append(attrs, fmt.Sprintf(`id="%s"`, html.EscapeString(id)))
			}
			if tag == "a" {
				href := strings.TrimSpace(getAttr(n, "href"))
				if href != "" {
					if isInternalHref(href) {
						resolved := resolveZipPath(chapterDir, href)
						if resolved != "" {
							attrs = append(attrs, `href="#"`, fmt.Sprintf(`data-epub-href="%s"`, html.EscapeString(resolved)))
						}
					} else if isSafeExternalHref(href) {
						attrs = append(attrs, fmt.Sprintf(`href="%s"`, html.EscapeString(href)), `target="_blank"`, `rel="noopener noreferrer"`)
					}
				}
			}
			if tag == "td" || tag == "th" {
				if cs := getAttr(n, "colspan"); isDigits(cs) {
					attrs = append(attrs, fmt.Sprintf(`colspan="%s"`, cs))
				}
				if rs := getAttr(n, "rowspan"); isDigits(rs) {
					attrs = append(attrs, fmt.Sprintf(`rowspan="%s"`, rs))
				}
			}
			if cls := sanitizeClass(getAttr(n, "class")); cls != "" {
				attrs = append(attrs, fmt.Sprintf(`class="%s"`, html.EscapeString(cls)))
			}
			if tag == "svg" {
				if vb := strings.TrimSpace(getAttr(n, "viewbox")); vb != "" {
					attrs = append(attrs, fmt.Sprintf(`viewBox="%s"`, html.EscapeString(vb)))
				}
			}

			outBuf.WriteByte('<')
			outBuf.WriteString(tag)
			for _, a := range attrs {
				outBuf.WriteByte(' ')
				outBuf.WriteString(a)
			}
			outBuf.WriteByte('>')
			if tag == "br" || tag == "hr" {
				return
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, false)
			}
			outBuf.WriteString("</")
			outBuf.WriteString(tag)
			outBuf.WriteByte('>')
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, false)
			}
		}
	}

	for c := root.FirstChild; c != nil; c = c.NextSibling {
		walk(c, false)
	}
	return outBuf.String(), strings.TrimSpace(textBuf.String()), nil
}

func findElement(n *html.Node, name string) *html.Node {
	if n.Type == html.ElementNode && strings.EqualFold(n.Data, name) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, name); found != nil {
			return found
		}
	}
	return nil
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		full := a.Key
		if a.Namespace != "" {
			full = a.Namespace + ":" + a.Key
		}
		if strings.EqualFold(full, key) || strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func rewriteAssetURL(raw, chapterDir string, bookID int64, apiPrefix string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	// Block external trackers, protocol-relative URLs, javascript, and unsafe data URIs.
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "//") ||
		strings.HasPrefix(lower, "javascript:") ||
		strings.HasPrefix(lower, "vbscript:") {
		return ""
	}
	if strings.HasPrefix(lower, "data:") {
		if strings.HasPrefix(lower, "data:image/png;") ||
			strings.HasPrefix(lower, "data:image/jpeg;") ||
			strings.HasPrefix(lower, "data:image/jpg;") ||
			strings.HasPrefix(lower, "data:image/gif;") ||
			strings.HasPrefix(lower, "data:image/webp;") {
			return s
		}
		return ""
	}
	resolved := resolveZipPath(chapterDir, s)
	if resolved == "" {
		return ""
	}
	if p, _, found := strings.Cut(resolved, "#"); found {
		resolved = p
	}
	// Escape each segment so slashes stay readable.
	parts := strings.Split(resolved, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	prefix := strings.TrimRight(strings.TrimSpace(apiPrefix), "/")
	return fmt.Sprintf("%s/api/books/%d/epub/asset/%s", prefix, bookID, strings.Join(parts, "/"))
}

func isInternalHref(href string) bool {
	lower := strings.ToLower(strings.TrimSpace(href))
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "//") ||
		strings.HasPrefix(lower, "mailto:") ||
		strings.HasPrefix(lower, "javascript:") ||
		strings.HasPrefix(lower, "vbscript:") ||
		strings.HasPrefix(lower, "data:") {
		return false
	}
	return true
}

func isSafeExternalHref(href string) bool {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return false
	}
	sc := strings.ToLower(u.Scheme)
	return (sc == "http" || sc == "https") && u.Host != ""
}

func resolveZipPath(baseDir, rel string) string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return ""
	}
	target, frag, hasFrag := strings.Cut(rel, "#")
	if decoded, err := url.PathUnescape(target); err == nil {
		target = decoded
	}
	var joined string
	if target == "" {
		if hasFrag {
			return "#" + frag
		}
		return ""
	}
	if strings.HasPrefix(target, "/") {
		joined = path.Clean(strings.TrimPrefix(target, "/"))
	} else {
		joined = path.Clean(path.Join(baseDir, target))
	}
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") || strings.HasPrefix(joined, "/") {
		return ""
	}
	if hasFrag && frag != "" {
		return joined + "#" + frag
	}
	return joined
}

func isDigits(s string) bool {
	if s == "" || len(s) > 4 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func sanitizeClass(s string) string {
	fields := strings.Fields(s)
	kept := make([]string, 0, len(fields))
	for _, f := range fields {
		clean := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				return r
			}
			return -1
		}, f)
		if clean != "" {
			kept = append(kept, clean)
		}
	}
	return strings.Join(kept, " ")
}
