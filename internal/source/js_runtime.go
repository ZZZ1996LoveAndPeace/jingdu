package source

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

const jsExecTimeout = 1500 * time.Millisecond

// CookieJar is a lightweight, thread-safe, per-source cookie store for JS book sources.
type CookieJar struct {
	mu      sync.RWMutex
	cookies map[string]map[string]string // host -> name -> value
}

// NewCookieJar creates an empty per-source cookie jar.
func NewCookieJar() *CookieJar {
	return &CookieJar{cookies: map[string]map[string]string{}}
}

func hostKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimSpace(rawURL))
	}
	return strings.ToLower(u.Hostname())
}

// SetCookie parses a cookie string ("a=1; b=2") and saves entries under rawURL's host.
func (j *CookieJar) SetCookie(rawURL, rawCookie string) {
	if j == nil || strings.TrimSpace(rawCookie) == "" {
		return
	}
	hk := hostKey(rawURL)
	if hk == "" {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	m := j.cookies[hk]
	if m == nil {
		m = map[string]string{}
		j.cookies[hk] = m
	}
	for _, part := range strings.Split(rawCookie, ";") {
		part = strings.TrimSpace(part)
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		lk := strings.ToLower(k)
		if k == "" || lk == "path" || lk == "domain" || lk == "expires" || lk == "max-age" || lk == "samesite" || lk == "httponly" || lk == "secure" {
			continue
		}
		m[k] = strings.TrimSpace(v)
	}
}

// SetFromHeader captures Set-Cookie headers from an HTTP response.
func (j *CookieJar) SetFromHeader(rawURL string, hdr http.Header) {
	if j == nil || hdr == nil {
		return
	}
	for _, sc := range hdr.Values("Set-Cookie") {
		// Only take the first "name=value" segment before attributes.
		first, _, _ := strings.Cut(sc, ";")
		j.SetCookie(rawURL, first)
	}
}

// GetCookieHeader formats stored cookies for an outgoing HTTP request.
func (j *CookieJar) GetCookieHeader(rawURL string) string {
	if j == nil {
		return ""
	}
	hk := hostKey(rawURL)
	j.mu.RLock()
	defer j.mu.RUnlock()
	m := j.cookies[hk]
	if len(m) == 0 {
		return ""
	}
	parts := make([]string, 0, len(m))
	for k, v := range m {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

// GetCookie returns either the full cookie header string or a specific cookie value.
func (j *CookieJar) GetCookie(rawURL, key string) string {
	if j == nil {
		return ""
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return j.GetCookieHeader(rawURL)
	}
	hk := hostKey(rawURL)
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.cookies[hk][key]
}

// RemoveCookie clears stored cookies for rawURL's host.
func (j *CookieJar) RemoveCookie(rawURL string) {
	if j == nil {
		return
	}
	hk := hostKey(rawURL)
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.cookies, hk)
}

// JSContext holds scoped execution state for evaluating Legado JS snippets in one source session.
type JSContext struct {
	ctx     context.Context
	engine  *Engine
	src     BookSource
	jar     *CookieJar
	vars    map[string]string
	cache   map[string]string
	book    map[string]any
	key     string
	page    int
	baseURL string
	doc     *DocNode
	srcVar  string
}

// NewJSContext initializes a sandboxed JS execution context bound strictly to engine (anti-SSRF).
func NewJSContext(ctx context.Context, engine *Engine, src BookSource, jar *CookieJar) *JSContext {
	if jar == nil {
		jar = NewCookieJar()
	}
	origin := strings.TrimRight(src.BookSourceURL, "/")
	if u, err := url.Parse(src.BookSourceURL); err == nil && u.Scheme != "" && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}
	return &JSContext{
		ctx:     ctx,
		engine:  engine,
		src:     src,
		jar:     jar,
		vars:    map[string]string{},
		cache:   map[string]string{},
		baseURL: src.BookSourceURL,
		page:    1,
		book: map[string]any{
			"name":            "",
			"author":          "",
			"origin":          origin,
			"bookUrl":         "",
			"tocUrl":          "",
			"durChapterTitle": "",
		},
	}
}

func (jc *JSContext) setDoc(doc *DocNode) {
	jc.doc = doc
	if doc != nil && doc.BaseURL != "" {
		jc.baseURL = doc.BaseURL
	}
}

func (jc *JSContext) setBookField(k, v string) {
	if v != "" {
		jc.book[k] = v
	}
}

// evalJS runs a JS snippet inside a fresh, timeout-bounded Goja VM with zero OS/FS access.
func (jc *JSContext) evalJS(code string, resultVal any, doc *DocNode) (any, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return resultVal, nil
	}
	curDoc := doc
	if curDoc == nil {
		curDoc = jc.doc
	}
	curBase := jc.baseURL
	if curDoc != nil && curDoc.BaseURL != "" {
		curBase = curDoc.BaseURL
	}
	curRaw := ""
	if curDoc != nil {
		curRaw = curDoc.Raw
	}

	vm := goja.New()
	timer := time.AfterFunc(jsExecTimeout, func() {
		vm.Interrupt("js execution timeout")
	})
	defer timer.Stop()

	// Bind standard context variables.
	_ = vm.Set("result", resultVal)
	_ = vm.Set("baseUrl", curBase)
	_ = vm.Set("src", curRaw)
	_ = vm.Set("key", jc.key)
	_ = vm.Set("page", jc.page)
	_ = vm.Set("book", jc.book)

	// source object
	sourceObj := map[string]any{
		"bookSourceUrl":     jc.src.BookSourceURL,
		"bookSourceName":    jc.src.BookSourceName,
		"bookSourceGroup":   jc.src.BookSourceGroup,
		"bookSourceComment": jc.src.BookSourceComment,
		"key":               jc.src.BookSourceURL,
		"getKey":            func() string { return jc.src.BookSourceURL },
		"getVariable":       func() string { return jc.srcVar },
		"setVariable":       func(v string) { jc.srcVar = v },
	}
	_ = vm.Set("source", sourceObj)

	// cookie object
	cookieObj := map[string]any{
		"getCookie": func(call goja.FunctionCall) goja.Value {
			u := argStr(call, 0)
			k := argStr(call, 1)
			return vm.ToValue(jc.jar.GetCookie(u, k))
		},
		"setCookie": func(call goja.FunctionCall) goja.Value {
			jc.jar.SetCookie(argStr(call, 0), argStr(call, 1))
			return goja.Undefined()
		},
		"removeCookie": func(call goja.FunctionCall) goja.Value {
			jc.jar.RemoveCookie(argStr(call, 0))
			return vm.ToValue("")
		},
	}
	_ = vm.Set("cookie", cookieObj)

	// cache object (in-memory per session)
	cacheObj := map[string]any{
		"get": func(k string) string { return jc.cache[k] },
		"put": func(k string, v any) { jc.cache[k] = fmt.Sprint(v) },
		"delete": func(k string) { delete(jc.cache, k) },
	}
	_ = vm.Set("cache", cacheObj)

	// java helper object — ALL HTTP calls go strictly through engine.doFetchWithJar (anti-SSRF!).
	fetchURL := func(method, rawURL, body string, headers map[string]string) string {
		if jc.engine == nil {
			return ""
		}
		target := ResolveURL(curBase, strings.TrimSpace(rawURL))
		if target == "" {
			return ""
		}
		spec, err := BuildRequest(curBase, target, jc.key, jc.page, string(jc.src.Header))
		if err != nil {
			return ""
		}
		if method != "" {
			spec.Method = method
		}
		if body != "" {
			spec.Body = body
		}
		for k, v := range headers {
			spec.Headers[k] = v
		}
		fCtx, cancel := context.WithTimeout(jc.ctx, 5*time.Second)
		defer cancel()
		out, _, err := jc.engine.doFetchWithJar(fCtx, spec, jc.jar)
		if err != nil {
			return ""
		}
		return out
	}

	activeDoc := curDoc
	javaObj := map[string]any{
		"ajax": func(rawURL string) string {
			return fetchURL("", rawURL, "", nil)
		},
		"connect": func(rawURL string) map[string]any {
			body := fetchURL("", rawURL, "", nil)
			return map[string]any{
				"body": func() string { return body },
			}
		},
		"get": func(call goja.FunctionCall) goja.Value {
			first := argStr(call, 0)
			// Legado overloads java.get(key) for KV lookup vs java.get(url, headers) for HTTP GET.
			if len(call.Arguments) >= 2 && (strings.HasPrefix(strings.ToLower(first), "http://") || strings.HasPrefix(strings.ToLower(first), "https://")) {
				hdrs := toStringMap(call.Arguments[1])
				body := fetchURL(http.MethodGet, first, "", hdrs)
				return vm.ToValue(map[string]any{
					"body": func() string { return body },
				})
			}
			return vm.ToValue(jc.vars[first])
		},
		"post": func(call goja.FunctionCall) goja.Value {
			rawURL := argStr(call, 0)
			body := argStr(call, 1)
			var hdrs map[string]string
			if len(call.Arguments) >= 3 {
				hdrs = toStringMap(call.Arguments[2])
			}
			resp := fetchURL(http.MethodPost, rawURL, body, hdrs)
			return vm.ToValue(map[string]any{
				"body": func() string { return resp },
			})
		},
		"put": func(k string, v any) any {
			jc.vars[k] = fmt.Sprint(v)
			return v
		},
		"setContent": func(call goja.FunctionCall) goja.Value {
			content := argStr(call, 0)
			b := argStr(call, 1)
			if b == "" {
				b = curBase
			}
			activeDoc = NewDocNode(content, b)
			return goja.Undefined()
		},
		"getString": func(call goja.FunctionCall) goja.Value {
			rule := argStr(call, 0)
			isURL := false
			if len(call.Arguments) >= 2 {
				isURL = call.Arguments[1].ToBoolean()
			}
			if activeDoc == nil {
				return vm.ToValue("")
			}
			return vm.ToValue(EvalString(activeDoc, rule, isURL))
		},
		"getStringList": func(call goja.FunctionCall) goja.Value {
			rule := argStr(call, 0)
			isURL := false
			if len(call.Arguments) >= 2 {
				isURL = call.Arguments[1].ToBoolean()
			}
			if activeDoc == nil {
				return vm.ToValue([]string{})
			}
			return vm.ToValue(EvalStrings(activeDoc, rule, isURL))
		},
		"getElements": func(rule string) []map[string]any {
			if activeDoc == nil {
				return nil
			}
			nodes := EvalList(activeDoc, rule)
			out := make([]map[string]any, 0, len(nodes))
			for _, n := range nodes {
				out = append(out, wrapDocNodeJS(vm, n))
			}
			return out
		},
		"getElement": func(rule string) []map[string]any {
			if activeDoc == nil {
				return nil
			}
			nodes := EvalList(activeDoc, rule)
			out := make([]map[string]any, 0, len(nodes))
			for _, n := range nodes {
				out = append(out, wrapDocNodeJS(vm, n))
			}
			return out
		},
		"md5Encode": func(s string) string {
			sum := md5.Sum([]byte(s))
			return hex.EncodeToString(sum[:])
		},
		"md5Encode16": func(s string) string {
			sum := md5.Sum([]byte(s))
			return hex.EncodeToString(sum[:])[8:24]
		},
		"base64Decode": func(s string) string {
			s = strings.TrimSpace(s)
			if b, err := base64.StdEncoding.DecodeString(s); err == nil {
				return string(b)
			}
			if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
				return string(b)
			}
			if b, err := base64.URLEncoding.DecodeString(s); err == nil {
				return string(b)
			}
			return ""
		},
		"base64Encode": func(s string) string {
			return base64.StdEncoding.EncodeToString([]byte(s))
		},
		"encodeURI": func(call goja.FunctionCall) goja.Value {
			s := argStr(call, 0)
			enc := argStr(call, 1)
			return vm.ToValue(encodeKeyword(s, enc))
		},
		"timeFormat": func(ts int64) string {
			if ts <= 0 {
				return ""
			}
			// Handle both seconds and milliseconds gracefully.
			if ts < 1e11 {
				ts *= 1000
			}
			return time.UnixMilli(ts).Format("2006/01/02 15:04")
		},
		"hexDecodeToString": func(s string) string {
			b, err := hex.DecodeString(strings.TrimSpace(s))
			if err != nil {
				return ""
			}
			return string(b)
		},
		"strToHex": func(s string) string {
			return hex.EncodeToString([]byte(s))
		},
		"htmlFormat": func(s string) string {
			return strings.Join(CleanContentHTML(s), "\n")
		},
		"t2s":       func(s string) string { return s },
		"s2t":       func(s string) string { return s },
		"log":       func(v any) any { return v },
		"toast":     func(v any) {},
		"longToast": func(v any) {},
		// Explicitly refuse interactive browser/CAPTCHA bypass APIs.
		"startBrowserAwait": func(call goja.FunctionCall) goja.Value {
			panic(vm.ToValue("requires interactive browser/verification, unsupported in headless mode"))
		},
		"startBrowser": func(call goja.FunctionCall) goja.Value {
			panic(vm.ToValue("requires interactive browser, unsupported in headless mode"))
		},
		"getVerificationCode": func(call goja.FunctionCall) goja.Value {
			panic(vm.ToValue("requires interactive verification code, unsupported in headless mode"))
		},
	}
	_ = vm.Set("java", javaObj)

	// Minimal org.jsoup.Jsoup.parse(html) shim used by common Legado CSRF-token scripts.
	orgObj := map[string]any{
		"jsoup": map[string]any{
			"Jsoup": map[string]any{
				"parse": func(rawHTML string) map[string]any {
					dq, err := goquery.NewDocumentFromReader(strings.NewReader(rawHTML))
					if err != nil {
						return wrapSelectionJS(vm, nil)
					}
					return wrapSelectionJS(vm, dq.Selection)
				},
			},
		},
	}
	_ = vm.Set("org", orgObj)

	// Preload optional source jsLib safely before running rule snippet.
	if lib := strings.TrimSpace(jc.src.JSLib); lib != "" {
		_, _ = vm.RunString(lib)
	}

	val, err := vm.RunString(code)
	if err != nil {
		return nil, err
	}
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return "", nil
	}
	return val.Export(), nil
}

func wrapDocNodeJS(vm *goja.Runtime, n *DocNode) map[string]any {
	if n == nil {
		return map[string]any{"text": func() string { return "" }, "html": func() string { return "" }, "attr": func(string) string { return "" }}
	}
	return map[string]any{
		"text": func() string {
			if n.HTMLNode != nil {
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
				walk(n.HTMLNode)
				return strings.TrimSpace(b.String())
			}
			return n.Raw
		},
		"html": func() string { return n.Raw },
		"attr": func(name string) string {
			if n.HTMLNode != nil {
				return attrVal(n.HTMLNode, name)
			}
			return ""
		},
		"select": func(css string) map[string]any {
			if n.HTMLNode == nil {
				return wrapSelectionJS(vm, nil)
			}
			sel := goquery.NewDocumentFromNode(n.HTMLNode).Find(css)
			return wrapSelectionJS(vm, sel)
		},
		"toString": func() string { return n.Raw },
	}
}

func wrapSelectionJS(vm *goja.Runtime, sel *goquery.Selection) map[string]any {
	if sel == nil {
		return map[string]any{
			"attr":   func(string) string { return "" },
			"text":   func() string { return "" },
			"html":   func() string { return "" },
			"size":   func() int { return 0 },
			"select": func(string) map[string]any { return wrapSelectionJS(vm, nil) },
			"first":  func() map[string]any { return wrapSelectionJS(vm, nil) },
			"eq":     func(int) map[string]any { return wrapSelectionJS(vm, nil) },
			"get":    func(int) map[string]any { return wrapSelectionJS(vm, nil) },
		}
	}
	return map[string]any{
		"attr": func(name string) string {
			v, _ := sel.Attr(name)
			return v
		},
		"text": func() string { return strings.TrimSpace(sel.Text()) },
		"html": func() string {
			h, _ := sel.Html()
			return h
		},
		"size": func() int { return sel.Length() },
		"select": func(css string) map[string]any {
			return wrapSelectionJS(vm, sel.Find(css))
		},
		"first": func() map[string]any { return wrapSelectionJS(vm, sel.First()) },
		"eq":    func(i int) map[string]any { return wrapSelectionJS(vm, sel.Eq(i)) },
		"get":   func(i int) map[string]any { return wrapSelectionJS(vm, sel.Eq(i)) },
	}
}

func argStr(call goja.FunctionCall, idx int) string {
	if idx >= len(call.Arguments) {
		return ""
	}
	v := call.Arguments[idx]
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return ""
	}
	return v.String()
}

func toStringMap(v goja.Value) map[string]string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil
	}
	exp := v.Export()
	m, ok := exp.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, val := range m {
		out[k] = fmt.Sprint(val)
	}
	return out
}

// --- Rule pipeline with <js>...</js>, @js:..., and {{...}} mustache support ---

type ruleSegment struct {
	isJS bool
	body string
}

var jsBlockTagRe = regexp.MustCompile(`(?is)<js>(.*?)</js>`)

func hasJSOrMustache(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "<js>") || strings.Contains(low, "@js:") || strings.Contains(s, "{{")
}

// splitRuleJS splits a Legado rule into ordered selector & JS transformation segments.
func splitRuleJS(rule string) []ruleSegment {
	var segs []ruleSegment
	pushText := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		// Handle trailing `@js:...` inside text chunks.
		if idx := indexCaseInsensitive(t, "@js:"); idx >= 0 {
			before := strings.TrimSpace(t[:idx])
			jsPart := strings.TrimSpace(t[idx+4:])
			if before != "" {
				segs = append(segs, ruleSegment{isJS: false, body: before})
			}
			if jsPart != "" {
				segs = append(segs, ruleSegment{isJS: true, body: jsPart})
			}
			return
		}
		segs = append(segs, ruleSegment{isJS: false, body: t})
	}

	pos := 0
	locs := jsBlockTagRe.FindAllStringSubmatchIndex(rule, -1)
	for _, loc := range locs {
		if loc[0] > pos {
			pushText(rule[pos:loc[0]])
		}
		jsBody := strings.TrimSpace(rule[loc[2]:loc[3]])
		if jsBody != "" {
			segs = append(segs, ruleSegment{isJS: true, body: jsBody})
		}
		pos = loc[1]
	}
	if pos < len(rule) {
		pushText(rule[pos:])
	}
	return segs
}

func indexCaseInsensitive(s, substr string) int {
	return strings.Index(strings.ToLower(s), strings.ToLower(substr))
}

var mustacheRe = regexp.MustCompile(`\{\{([^}]+)\}\}`)

// expandMustache evaluates `{{...}}` placeholders inside rules or URLs using current doc/JS context.
func (jc *JSContext) expandMustache(s string, doc *DocNode, resultVal any, forURL bool) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	return mustacheRe.ReplaceAllStringFunc(s, func(match string) string {
		inner := strings.TrimSpace(match[2 : len(match)-2])
		if inner == "" {
			return ""
		}
		// Keep URL keyword/page placeholders intact when expanding URL templates before BuildRequest.
		if forURL && (inner == "key" || inner == "page") {
			return match
		}
		if strings.HasPrefix(inner, "@@") {
			if doc == nil {
				return ""
			}
			return EvalString(doc, strings.TrimSpace(inner[2:]), false)
		}
		if strings.HasPrefix(inner, "$.") || strings.HasPrefix(inner, "$[") {
			if doc == nil {
				return ""
			}
			return EvalString(doc, inner, false)
		}
		val, err := jc.evalJS(inner, resultVal, doc)
		if err != nil || val == nil {
			return ""
		}
		return fmt.Sprint(val)
	})
}

// EvalStringJS evaluates a string rule with full support for CSS/XPath/JSONPath,
// inline {{...}} mustache, <js>...</js>, and @js:... chains.
func (jc *JSContext) EvalStringJS(doc *DocNode, rule string, resolveURL bool) string {
	rule = strings.TrimSpace(rule)
	if doc == nil || rule == "" {
		return ""
	}
	if jc == nil || !hasJSOrMustache(rule) {
		return EvalString(doc, rule, resolveURL)
	}

	segs := splitRuleJS(rule)
	var current any = doc.Raw
	for i, seg := range segs {
		if seg.isJS {
			// Inside JS, expand any {{key}} / {{page}} only if present in URL builder strings.
			code := seg.body
			out, err := jc.evalJS(code, current, doc)
			if err != nil {
				return ""
			}
			current = out
		} else {
			expanded := jc.expandMustache(seg.body, doc, current, false)
			// If rule contains template literal like `/api/book/{{$.id}}` with no trailing selector,
			// treat expanded literal directly when it looks like a URL/text template rather than CSS.
			if i == 0 && strings.Contains(seg.body, "{{") && !isLikelySelector(expanded, seg.body) {
				current = expanded
			} else {
				current = EvalString(doc, expanded, false)
			}
		}
	}
	out := strings.TrimSpace(valueToString(current))
	if resolveURL && out != "" {
		out = ResolveURL(doc.BaseURL, out)
	}
	return out
}

func isLikelySelector(expanded, orig string) bool {
	if strings.Contains(expanded, "://") || strings.HasPrefix(expanded, "/") || strings.Contains(orig, "🔥") || strings.Contains(orig, "🔖") {
		return false
	}
	return strings.HasPrefix(expanded, "class.") || strings.HasPrefix(expanded, "id.") ||
		strings.HasPrefix(expanded, "tag.") || strings.HasPrefix(expanded, "//") ||
		strings.HasPrefix(expanded, "$.") || strings.HasPrefix(expanded, "@css:") ||
		strings.HasPrefix(expanded, "@XPath:") || strings.HasPrefix(expanded, "@Json:")
}

// EvalListJS evaluates a list rule (bookList / chapterList) supporting <js> and @js: transformations.
func (jc *JSContext) EvalListJS(doc *DocNode, rule string) []*DocNode {
	rule = strings.TrimSpace(rule)
	if doc == nil || rule == "" {
		return nil
	}
	if jc == nil || !hasJSOrMustache(rule) {
		return EvalList(doc, rule)
	}

	segs := splitRuleJS(rule)
	var current any = doc.Raw
	var currentNodes []*DocNode

	for _, seg := range segs {
		if seg.isJS {
			out, err := jc.evalJS(seg.body, current, doc)
			if err != nil {
				return nil
			}
			currentNodes = jsValueToDocNodes(out, doc.BaseURL)
			current = out
		} else {
			expanded := jc.expandMustache(seg.body, doc, current, false)
			currentNodes = EvalList(doc, expanded)
			// Pass raw HTML slice or joined text into subsequent JS block if present.
			if len(currentNodes) == 1 {
				current = currentNodes[0].Raw
			} else {
				raws := make([]string, len(currentNodes))
				for i, n := range currentNodes {
					raws[i] = n.Raw
				}
				current = strings.Join(raws, "\n")
			}
		}
	}
	return currentNodes
}

func jsValueToDocNodes(v any, baseURL string) []*DocNode {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case string:
		return []*DocNode{NewDocNode(x, baseURL)}
	case []any:
		out := make([]*DocNode, 0, len(x))
		for _, item := range x {
			switch it := item.(type) {
			case string:
				out = append(out, NewDocNode(it, baseURL))
			default:
				raw, _ := json.Marshal(it)
				out = append(out, &DocNode{Raw: string(raw), JSONVal: it, IsJSON: true, BaseURL: baseURL})
			}
		}
		return out
	case []map[string]any:
		out := make([]*DocNode, 0, len(x))
		for _, item := range x {
			raw, _ := json.Marshal(item)
			out = append(out, &DocNode{Raw: string(raw), JSONVal: item, IsJSON: true, BaseURL: baseURL})
		}
		return out
	default:
		raw, err := json.Marshal(x)
		if err != nil {
			return []*DocNode{NewDocNode(fmt.Sprint(x), baseURL)}
		}
		var arr []any
		if json.Unmarshal(raw, &arr) == nil {
			return jsValueToDocNodes(arr, baseURL)
		}
		return []*DocNode{{Raw: string(raw), JSONVal: x, IsJSON: true, BaseURL: baseURL}}
	}
}

// EvalURLTemplate evaluates searchUrl/bookUrl/tocUrl containing optional <js>, @js:, or {{...}}.
func (jc *JSContext) EvalURLTemplate(baseURL, tpl, keyword string, page int, sourceHeader string) (*RequestSpec, error) {
	jc.key = keyword
	jc.page = page
	if jc.baseURL == "" {
		jc.baseURL = baseURL
	}
	work := strings.TrimSpace(tpl)

	if hasJSOrMustache(work) {
		segs := splitRuleJS(work)
		var buf strings.Builder
		var last any = work
		for _, seg := range segs {
			if seg.isJS {
				out, err := jc.evalJS(seg.body, last, jc.doc)
				if err != nil {
					return nil, fmt.Errorf("js url template error: %w", err)
				}
				last = out
				s := strings.TrimSpace(valueToString(out))
				if s != "" {
					buf.Reset()
					buf.WriteString(s)
				}
			} else {
				expanded := jc.expandMustache(seg.body, jc.doc, last, true)
				expanded = strings.TrimSpace(expanded)
				if expanded != "" {
					if buf.Len() > 0 {
						buf.WriteByte('\n')
					}
					buf.WriteString(expanded)
					last = expanded
				}
			}
		}
		work = strings.TrimSpace(buf.String())
		// If JS cleared cookies in line 1 (`{{cookie.removeCookie(...)}}\n/search...`), drop blank lines.
		lines := strings.Split(work, "\n")
		kept := make([]string, 0, len(lines))
		for _, ln := range lines {
			ln = strings.TrimSpace(ln)
			if ln != "" {
				kept = append(kept, ln)
			}
		}
		work = strings.Join(kept, "\n")
	}

	hdr := sourceHeader
	if hdr != "" && hasJSOrMustache(hdr) {
		hdr = jc.EvalStringJS(&DocNode{Raw: hdr, BaseURL: baseURL}, hdr, false)
	}

	return BuildRequest(baseURL, work, keyword, page, hdr)
}

func valueToString(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case []string:
		return strings.Join(x, "\n")
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			s := strings.TrimSpace(fmt.Sprint(it))
			if s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return fmt.Sprint(x)
	}
}
