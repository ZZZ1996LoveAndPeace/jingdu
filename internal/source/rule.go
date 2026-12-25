package source

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/htmlquery"
	"github.com/ohler55/ojg/jp"
	"golang.org/x/net/html"
)

// DocNode wraps either an HTML node, a JSON value, or a raw string so all rule modes share one interface.
type DocNode struct {
	Raw      string
	HTMLNode *html.Node
	JSONVal  any
	IsJSON   bool
	BaseURL  string
}

// NewDocNode constructs a DocNode from an HTTP response body (auto-detecting JSON vs HTML).
func NewDocNode(raw string, baseURL string) *DocNode {
	dn := &DocNode{Raw: raw, BaseURL: baseURL}
	trim := strings.TrimSpace(raw)
	if strings.HasPrefix(trim, "{") || strings.HasPrefix(trim, "[") {
		var v any
		if err := json.Unmarshal([]byte(trim), &v); err == nil {
			dn.JSONVal = v
			dn.IsJSON = true
			return dn
		}
	}
	if n, err := htmlquery.Parse(strings.NewReader(raw)); err == nil {
		dn.HTMLNode = n
	}
	return dn
}

// EvalList evaluates a Legado list rule (e.g. bookList or chapterList) returning matching DocNodes.
func EvalList(doc *DocNode, rule string) []*DocNode {
	rule = strings.TrimSpace(rule)
	if doc == nil || rule == "" {
		return nil
	}
	// Strip optional leading '+' (Legado reverse marker) / '-' (reversed list indicator).
	reverse := false
	if strings.HasPrefix(rule, "-") {
		reverse = true
		rule = strings.TrimSpace(rule[1:])
	} else if strings.HasPrefix(rule, "+") {
		rule = strings.TrimSpace(rule[1:])
	}

	nodes := evalListComb(doc, rule)
	if reverse && len(nodes) > 1 {
		for i, j := 0, len(nodes)-1; i < j; i, j = i+1, j-1 {
			nodes[i], nodes[j] = nodes[j], nodes[i]
		}
	}
	return nodes
}

func evalListComb(doc *DocNode, rule string) []*DocNode {
	if parts := splitTopLevel(rule, "||"); len(parts) > 1 {
		for _, p := range parts {
			if got := evalListComb(doc, p); len(got) > 0 {
				return got
			}
		}
		return nil
	}
	if parts := splitTopLevel(rule, "%%"); len(parts) > 1 {
		lists := make([][]*DocNode, len(parts))
		maxLen := 0
		for i, p := range parts {
			lists[i] = evalListComb(doc, p)
			if len(lists[i]) > maxLen {
				maxLen = len(lists[i])
			}
		}
		var out []*DocNode
		for row := 0; row < maxLen; row++ {
			for _, l := range lists {
				if row < len(l) {
					out = append(out, l[row])
				}
			}
		}
		return out
	}
	if parts := splitTopLevel(rule, "&&"); len(parts) > 1 {
		var out []*DocNode
		for _, p := range parts {
			out = append(out, evalListComb(doc, p)...)
		}
		return out
	}

	expr, _, _, _ := splitRegexSuffix(rule)
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil
	}

	// JSONPath mode.
	if strings.HasPrefix(expr, "@Json:") || strings.HasPrefix(expr, "$.") || strings.HasPrefix(expr, "$[") {
		p := strings.TrimSpace(strings.TrimPrefix(expr, "@Json:"))
		return evalJSONList(doc, p)
	}
	// XPath mode.
	if strings.HasPrefix(expr, "@XPath:") || strings.HasPrefix(expr, "//") || strings.HasPrefix(expr, "./") {
		p := strings.TrimSpace(strings.TrimPrefix(expr, "@XPath:"))
		return evalXPathList(doc, p)
	}
	// CSS / Legado Jsoup shorthand mode.
	p := strings.TrimSpace(strings.TrimPrefix(expr, "@css:"))
	return evalCSSList(doc, p)
}

// EvalString evaluates a rule returning a single extracted string, with optional regex replace.
func EvalString(doc *DocNode, rule string, resolveURL bool) string {
	vals := EvalStrings(doc, rule, resolveURL)
	if len(vals) == 0 {
		return ""
	}
	return strings.TrimSpace(strings.Join(vals, "\n"))
}

// EvalStrings evaluates a rule returning all extracted string values.
func EvalStrings(doc *DocNode, rule string, resolveURL bool) []string {
	rule = strings.TrimSpace(rule)
	if doc == nil || rule == "" {
		return nil
	}
	vals := evalStringsComb(doc, rule, resolveURL)
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if resolveURL {
			v = ResolveURL(doc.BaseURL, v)
		}
		out = append(out, v)
	}
	return out
}

func evalStringsComb(doc *DocNode, rule string, resolveURL bool) []string {
	if parts := splitTopLevel(rule, "||"); len(parts) > 1 {
		for _, p := range parts {
			if got := evalStringsComb(doc, p, resolveURL); hasNonEmpty(got) {
				return got
			}
		}
		return nil
	}
	if parts := splitTopLevel(rule, "%%"); len(parts) > 1 {
		lists := make([][]string, len(parts))
		maxLen := 0
		for i, p := range parts {
			lists[i] = evalStringsComb(doc, p, resolveURL)
			if len(lists[i]) > maxLen {
				maxLen = len(lists[i])
			}
		}
		var out []string
		for row := 0; row < maxLen; row++ {
			for _, l := range lists {
				if row < len(l) {
					out = append(out, l[row])
				}
			}
		}
		return out
	}
	if parts := splitTopLevel(rule, "&&"); len(parts) > 1 {
		var out []string
		for _, p := range parts {
			out = append(out, evalStringsComb(doc, p, resolveURL)...)
		}
		return out
	}

	expr, pat, rep, onlyFirst := splitRegexSuffix(rule)
	expr = strings.TrimSpace(expr)

	var vals []string
	switch {
	case strings.HasPrefix(expr, ":"):
		// Regex-only rule on raw text.
		re, err := regexp.Compile(expr[1:])
		if err == nil {
			matches := re.FindAllStringSubmatch(doc.Raw, -1)
			for _, m := range matches {
				if len(m) > 1 {
					vals = append(vals, m[1])
				} else if len(m) == 1 {
					vals = append(vals, m[0])
				}
			}
		}
	case strings.HasPrefix(expr, "@Json:") || strings.HasPrefix(expr, "$.") || strings.HasPrefix(expr, "$["):
		p := strings.TrimSpace(strings.TrimPrefix(expr, "@Json:"))
		vals = evalJSONStrings(doc, p)
	case strings.HasPrefix(expr, "@XPath:") || strings.HasPrefix(expr, "//") || strings.HasPrefix(expr, "./"):
		p := strings.TrimSpace(strings.TrimPrefix(expr, "@XPath:"))
		vals = evalXPathStrings(doc, p)
	case expr != "":
		p := strings.TrimSpace(strings.TrimPrefix(expr, "@css:"))
		vals = evalCSSStrings(doc, p)
	default:
		vals = []string{doc.Raw}
	}

	if pat != "" {
		re, err := regexp.Compile(pat)
		if err == nil {
			next := make([]string, 0, len(vals))
			for _, v := range vals {
				if onlyFirst {
					loc := re.FindStringIndex(v)
					if loc != nil {
						next = append(next, re.ReplaceAllString(v[loc[0]:loc[1]], rep))
					}
				} else {
					next = append(next, re.ReplaceAllString(v, rep))
				}
			}
			vals = next
		}
	}
	return vals
}

func hasNonEmpty(list []string) bool {
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

// --- JSONPath ---

func evalJSONList(doc *DocNode, pathExpr string) []*DocNode {
	val := doc.JSONVal
	if !doc.IsJSON {
		if err := json.Unmarshal([]byte(strings.TrimSpace(doc.Raw)), &val); err != nil {
			return nil
		}
	}
	x, err := jp.ParseString(pathExpr)
	if err != nil {
		return nil
	}
	results := x.Get(val)
	var out []*DocNode
	for _, item := range results {
		// Unwrap array results when selecting e.g. $.data.books.
		if arr, ok := item.([]any); ok && len(results) == 1 {
			for _, el := range arr {
				raw, _ := json.Marshal(el)
				out = append(out, &DocNode{Raw: string(raw), JSONVal: el, IsJSON: true, BaseURL: doc.BaseURL})
			}
			continue
		}
		raw, _ := json.Marshal(item)
		out = append(out, &DocNode{Raw: string(raw), JSONVal: item, IsJSON: true, BaseURL: doc.BaseURL})
	}
	return out
}

func evalJSONStrings(doc *DocNode, pathExpr string) []string {
	val := doc.JSONVal
	if !doc.IsJSON {
		if err := json.Unmarshal([]byte(strings.TrimSpace(doc.Raw)), &val); err != nil {
			return nil
		}
	}
	x, err := jp.ParseString(pathExpr)
	if err != nil {
		return nil
	}
	results := x.Get(val)
	out := make([]string, 0, len(results))
	for _, item := range results {
		switch v := item.(type) {
		case string:
			out = append(out, v)
		case nil:
			continue
		default:
			b, _ := json.Marshal(v)
			out = append(out, string(b))
		}
	}
	return out
}

// --- XPath ---

func ensureHTMLNode(doc *DocNode) *html.Node {
	if doc.HTMLNode != nil {
		return doc.HTMLNode
	}
	n, err := htmlquery.Parse(strings.NewReader(doc.Raw))
	if err != nil {
		return nil
	}
	return n
}

func evalXPathList(doc *DocNode, expr string) []*DocNode {
	root := ensureHTMLNode(doc)
	if root == nil {
		return nil
	}
	nodes, err := htmlquery.QueryAll(root, expr)
	if err != nil {
		return nil
	}
	out := make([]*DocNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, &DocNode{Raw: htmlquery.OutputHTML(n, true), HTMLNode: n, BaseURL: doc.BaseURL})
	}
	return out
}

func evalXPathStrings(doc *DocNode, expr string) []string {
	root := ensureHTMLNode(doc)
	if root == nil {
		return nil
	}
	nodes, err := htmlquery.QueryAll(root, expr)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, htmlquery.InnerText(n))
	}
	return out
}

// --- CSS & Legado Jsoup Shorthand ---

func evalCSSList(doc *DocNode, chain string) []*DocNode {
	root := ensureHTMLNode(doc)
	if root == nil {
		return nil
	}
	nodes := selectChain(root, chain)
	out := make([]*DocNode, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, &DocNode{Raw: htmlquery.OutputHTML(n, true), HTMLNode: n, BaseURL: doc.BaseURL})
	}
	return out
}

func evalCSSStrings(doc *DocNode, chain string) []string {
	root := ensureHTMLNode(doc)
	if root == nil {
		return nil
	}
	segments := splitChain(chain)
	if len(segments) == 0 {
		return nil
	}

	last := strings.TrimSpace(segments[len(segments)-1])
	var targetNodes []*html.Node
	extractMode := ""

	if isTerminalExtractor(last) {
		extractMode = last
		if len(segments) > 1 {
			targetNodes = selectChainNodes([]*html.Node{root}, segments[:len(segments)-1])
		} else {
			targetNodes = []*html.Node{root}
		}
	} else {
		targetNodes = selectChainNodes([]*html.Node{root}, segments)
		extractMode = "text"
	}

	out := make([]string, 0, len(targetNodes))
	for _, n := range targetNodes {
		switch strings.ToLower(extractMode) {
		case "text":
			out = append(out, htmlquery.InnerText(n))
		case "textnodes":
			var lines []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					if t := strings.TrimSpace(c.Data); t != "" {
						lines = append(lines, t)
					}
				}
			}
			out = append(out, strings.Join(lines, "\n"))
		case "owntext":
			var b strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					b.WriteString(c.Data)
				}
			}
			out = append(out, strings.TrimSpace(b.String()))
		case "html":
			out = append(out, htmlquery.OutputHTML(n, false))
		case "all":
			out = append(out, htmlquery.OutputHTML(n, true))
		default:
			// Attribute extractor (href, src, content, title, alt, data-*).
			if v := attrVal(n, extractMode); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

func isTerminalExtractor(seg string) bool {
	low := strings.ToLower(strings.TrimSpace(seg))
	if low == "" {
		return false
	}
	switch low {
	case "text", "textnodes", "owntext", "html", "all",
		"href", "src", "content", "title", "alt", "value", "data-src", "data-original", "data-href":
		return true
	}
	return strings.HasPrefix(low, "data-")
}

func attrVal(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return a.Val
		}
	}
	return ""
}

func selectChain(root *html.Node, chain string) []*html.Node {
	return selectChainNodes([]*html.Node{root}, splitChain(chain))
}

func selectChainNodes(current []*html.Node, segments []string) []*html.Node {
	nodes := current
	for _, rawSeg := range segments {
		seg := strings.TrimSpace(rawSeg)
		if seg == "" {
			continue
		}
		selector, sliceSpec, excludeSpec := parseSegmentSpec(seg)
		var next []*html.Node
		for _, cur := range nodes {
			if strings.EqualFold(selector, "children") {
				for c := cur.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode {
						next = append(next, c)
					}
				}
				continue
			}
			cssSel := translateLegadoSelector(selector)
			gq := goquery.NewDocumentFromNode(cur)
			if cssSel == "" {
				next = append(next, cur)
				continue
			}
			gq.Find(cssSel).Each(func(_ int, s *goquery.Selection) {
				if len(s.Nodes) > 0 {
					next = append(next, s.Nodes[0])
				}
			})
		}
		next = applyExclude(next, excludeSpec)
		next = applySlice(next, sliceSpec)
		nodes = next
		if len(nodes) == 0 {
			return nil
		}
	}
	return nodes
}

func translateLegadoSelector(sel string) string {
	sel = strings.TrimSpace(sel)
	switch {
	case strings.HasPrefix(sel, "class."):
		cls := strings.TrimPrefix(sel, "class.")
		parts := strings.Fields(cls)
		var b strings.Builder
		for _, p := range parts {
			b.WriteByte('.')
			b.WriteString(p)
		}
		return b.String()
	case strings.HasPrefix(sel, "id."):
		return "#" + strings.TrimPrefix(sel, "id.")
	case strings.HasPrefix(sel, "tag."):
		return strings.TrimPrefix(sel, "tag.")
	default:
		return sel
	}
}

var (
	segBracketIdxRe = regexp.MustCompile(`^(.*?)\[([^\]]+)\]$`)
	segExcludeRe    = regexp.MustCompile(`^(.*?)!([0-9:,%\-]+)$`)
	segDotIdxRe     = regexp.MustCompile(`^(.*)\.(-?\d+)$`)
)

func parseSegmentSpec(seg string) (selector string, sliceSpec string, excludeSpec string) {
	selector = seg
	if m := segExcludeRe.FindStringSubmatch(selector); len(m) == 3 {
		selector = strings.TrimSpace(m[1])
		excludeSpec = strings.TrimSpace(m[2])
	}
	if m := segBracketIdxRe.FindStringSubmatch(selector); len(m) == 3 && !strings.Contains(m[2], "=") {
		selector = strings.TrimSpace(m[1])
		sliceSpec = strings.TrimSpace(m[2])
		return selector, sliceSpec, excludeSpec
	}
	// Only treat trailing .N as index when base starts with Legado shorthand or looks like tag/selector.
	if m := segDotIdxRe.FindStringSubmatch(selector); len(m) == 3 {
		selector = strings.TrimSpace(m[1])
		sliceSpec = m[2]
	}
	return selector, sliceSpec, excludeSpec
}

func applyExclude(nodes []*html.Node, spec string) []*html.Node {
	if spec == "" || len(nodes) == 0 {
		return nodes
	}
	skip := make(map[int]bool)
	for _, part := range strings.Split(spec, ":") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, ",") {
			for _, sub := range strings.Split(part, ",") {
				if idx, err := strconv.Atoi(strings.TrimSpace(sub)); err == nil {
					if idx < 0 {
						idx = len(nodes) + idx
					}
					skip[idx] = true
				}
			}
			continue
		}
		if idx, err := strconv.Atoi(part); err == nil {
			if idx < 0 {
				idx = len(nodes) + idx
			}
			skip[idx] = true
		}
	}
	// Handle range "a:b" (Legado skip from a to b exclusive).
	if strings.Count(spec, ":") == 1 && !strings.Contains(spec, ",") {
		ab := strings.Split(spec, ":")
		a, errA := strconv.Atoi(strings.TrimSpace(ab[0]))
		b, errB := strconv.Atoi(strings.TrimSpace(ab[1]))
		if errA == nil && errB == nil {
			if a < 0 {
				a = len(nodes) + a
			}
			if b < 0 {
				b = len(nodes) + b
			}
			skip = make(map[int]bool)
			for i := a; i < b; i++ {
				skip[i] = true
			}
		}
	}
	out := make([]*html.Node, 0, len(nodes))
	for i, n := range nodes {
		if !skip[i] {
			out = append(out, n)
		}
	}
	return out
}

func applySlice(nodes []*html.Node, spec string) []*html.Node {
	if spec == "" || len(nodes) == 0 {
		return nodes
	}
	if strings.Contains(spec, ":") {
		parts := strings.SplitN(spec, ":", 2)
		start, end := 0, len(nodes)
		if strings.TrimSpace(parts[0]) != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil {
				if n < 0 {
					n = len(nodes) + n
				}
				start = n
			}
		}
		if strings.TrimSpace(parts[1]) != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
				if n < 0 {
					n = len(nodes) + n
				}
				end = n
			}
		}
		if start < 0 {
			start = 0
		}
		if end > len(nodes) {
			end = len(nodes)
		}
		if start >= end {
			return nil
		}
		return nodes[start:end]
	}
	idx, err := strconv.Atoi(spec)
	if err != nil {
		return nodes
	}
	if idx < 0 {
		idx = len(nodes) + idx
	}
	if idx < 0 || idx >= len(nodes) {
		return nil
	}
	return []*html.Node{nodes[idx]}
}

func splitTopLevel(s, sep string) []string {
	var parts []string
	var buf strings.Builder
	depth := 0
	inQuote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			buf.WriteByte(c)
			if c == inQuote && (i == 0 || s[i-1] != '\\') {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			buf.WriteByte(c)
			continue
		}
		if c == '[' || c == '(' {
			depth++
			buf.WriteByte(c)
			continue
		}
		if (c == ']' || c == ')') && depth > 0 {
			depth--
			buf.WriteByte(c)
			continue
		}
		if depth == 0 && strings.HasPrefix(s[i:], sep) {
			parts = append(parts, strings.TrimSpace(buf.String()))
			buf.Reset()
			i += len(sep) - 1
			continue
		}
		buf.WriteByte(c)
	}
	parts = append(parts, strings.TrimSpace(buf.String()))
	return parts
}

func splitChain(chain string) []string {
	return splitTopLevel(chain, "@")
}

func splitRegexSuffix(rule string) (expr, pattern, replacement string, onlyFirst bool) {
	idx := strings.Index(rule, "##")
	if idx < 0 {
		return rule, "", "", false
	}
	expr = rule[:idx]
	rest := rule[idx+2:]
	if strings.HasSuffix(rest, "###") {
		onlyFirst = true
		rest = strings.TrimSuffix(rest, "###")
	}
	pat, rep, hasRep := strings.Cut(rest, "##")
	pattern = pat
	if hasRep {
		replacement = rep
	}
	return expr, pattern, replacement, onlyFirst
}

// ResolveURL resolves a possibly relative URL against baseURL.
func ResolveURL(baseURL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "http://") || strings.HasPrefix(strings.ToLower(raw), "https://") {
		return raw
	}
	if baseURL == "" {
		return raw
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return raw
	}
	rel, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return base.ResolveReference(rel).String()
}

// CleanContentHTML strips tags and turns <br>/<p>/<div> breaks into clean paragraphs.
func CleanContentHTML(rawHTML string) []string {
	if strings.TrimSpace(rawHTML) == "" {
		return []string{}
	}
	s := rawHTML
	// Convert common block breaks into newlines before parsing.
	reBreak := regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>|</h[1-6]>`)
	s = reBreak.ReplaceAllString(s, "\n")
	// Remove script/style contents.
	reDrop := regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	s = reDrop.ReplaceAllString(s, "")
	// Parse remaining text safely.
	doc, err := htmlquery.Parse(strings.NewReader("<div>" + s + "</div>"))
	var text string
	if err == nil {
		text = htmlquery.InnerText(doc)
	} else {
		text = s
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\u00a0", " ")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(strings.TrimLeft(ln, "\u3000"))
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

// ApplyPurify applies replacement/purify rules to a chapter title or content text.
func ApplyPurify(text string, rules []PurifyRuleRecordInput, isTitle bool) string {
	out := text
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if isTitle && !r.ScopeTitle {
			continue
		}
		if !isTitle && !r.ScopeContent {
			continue
		}
		if r.Pattern == "" {
			continue
		}
		if r.IsRegex {
			if re, err := regexp.Compile(r.Pattern); err == nil {
				out = re.ReplaceAllString(out, r.Replacement)
			}
		} else {
			out = strings.ReplaceAll(out, r.Pattern, r.Replacement)
		}
	}
	return out
}

// PurifyRuleRecordInput decouples source engine from store package.
type PurifyRuleRecordInput struct {
	Pattern      string
	Replacement  string
	IsRegex      bool
	ScopeTitle   bool
	ScopeContent bool
	Enabled      bool
}

// Debug helper unused warning guard.
var _ = bytes.NewReader
