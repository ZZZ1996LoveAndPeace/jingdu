package source

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"reader-tool/internal/parser/txt"
	"reader-tool/internal/security"
)

const (
	defaultUserAgent   = "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36"
	maxConcurrentHosts = 20
	perSourceTimeout   = 6 * time.Second
	searchTotalBudget  = 14 * time.Second
	maxTocPages        = 20
	maxContentPages    = 10
)

// SearchResult represents a book discovered from an online Legado source.
type SearchResult struct {
	SourceID      int64  `json:"source_id"`
	SourceName    string `json:"source_name"`
	Title         string `json:"title"`
	Author        string `json:"author"`
	Intro         string `json:"intro"`
	Kind          string `json:"kind"`
	LatestChapter string `json:"latest_chapter"`
	CoverURL      string `json:"cover_url"`
	BookURL       string `json:"book_url"`
}

// BookInfo represents detailed metadata parsed from a source book page.
type BookInfo struct {
	Title         string `json:"title"`
	Author        string `json:"author"`
	Intro         string `json:"intro"`
	LatestChapter string `json:"latest_chapter"`
	CoverURL      string `json:"cover_url"`
	TocURL        string `json:"toc_url"`
}

// TocItem represents a single chapter link parsed from a source TOC page.
type TocItem struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// SourceInput couples a DB source ID with its parsed Legado definition.
type SourceInput struct {
	ID     int64
	Name   string
	Source BookSource
}

// DiagnosticStep records timing and outcome for one stage of source testing.
type DiagnosticStep struct {
	Step       string `json:"step"`
	OK         bool   `json:"ok"`
	DurationMS int64  `json:"duration_ms"`
	Summary    string `json:"summary,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Engine executes Legado-compatible rule chains (including sandboxed JS) over an SSRF-safe HTTP client.
type Engine struct {
	httpClient       *http.Client
	allowNonStdPorts bool
	maxHTMLBytes     int64
	userAgent        string
	enforceValidate  bool

	sem     chan struct{}
	rateMu  sync.Mutex
	lastHit map[string]time.Time

	jarMu sync.Mutex
	jars  map[string]*CookieJar
}

// NewEngine creates a production Engine backed by security.SafeHTTPClient.
func NewEngine(allowNonStdPorts bool, maxHTMLBytes int64) *Engine {
	if maxHTMLBytes <= 0 {
		maxHTMLBytes = 5 << 20
	}
	return &Engine{
		httpClient: security.SafeHTTPClient(security.Options{
			AllowNonStandardPorts: allowNonStdPorts,
			DialTimeout:           5 * time.Second,
			RequestTimeout:        15 * time.Second,
			MaxRedirects:          5,
		}),
		allowNonStdPorts: allowNonStdPorts,
		maxHTMLBytes:     maxHTMLBytes,
		userAgent:        defaultUserAgent,
		enforceValidate:  true,
		sem:              make(chan struct{}, maxConcurrentHosts),
		lastHit:          map[string]time.Time{},
		jars:             map[string]*CookieJar{},
	}
}

// NewTestEngine creates an Engine with a custom HTTP client strictly for unit tests against httptest.
func NewTestEngine(client *http.Client) *Engine {
	return &Engine{
		httpClient:      client,
		maxHTMLBytes:    5 << 20,
		userAgent:       defaultUserAgent,
		enforceValidate: false,
		sem:             make(chan struct{}, maxConcurrentHosts),
		lastHit:         map[string]time.Time{},
		jars:            map[string]*CookieJar{},
	}
}

func (e *Engine) jarFor(sourceURL string) *CookieJar {
	key := strings.TrimSpace(sourceURL)
	e.jarMu.Lock()
	defer e.jarMu.Unlock()
	j := e.jars[key]
	if j == nil {
		j = NewCookieJar()
		e.jars[key] = j
	}
	return j
}

func (e *Engine) throttle(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	host := strings.ToLower(u.Host)
	if host == "" {
		return nil
	}
	const minGap = 350 * time.Millisecond
	e.rateMu.Lock()
	prev := e.lastHit[host]
	wait := minGap - time.Since(prev)
	if wait > 0 {
		e.lastHit[host] = prev.Add(minGap)
	} else {
		e.lastHit[host] = time.Now()
		wait = 0
	}
	e.rateMu.Unlock()

	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

func (e *Engine) doFetch(ctx context.Context, spec *RequestSpec) (string, string, error) {
	body, finalURL, err := e.doFetchWithJar(ctx, spec, nil)
	return body, finalURL, err
}

func (e *Engine) doFetchWithJar(ctx context.Context, spec *RequestSpec, jar *CookieJar) (string, string, error) {
	if e.enforceValidate {
		if _, err := security.ValidateURL(spec.URL, e.allowNonStdPorts); err != nil {
			return "", "", err
		}
	}
	if err := e.throttle(ctx, spec.URL); err != nil {
		return "", "", err
	}

	var bodyReader *strings.Reader
	if spec.Method == http.MethodPost {
		bodyReader = strings.NewReader(spec.Body)
	} else {
		bodyReader = strings.NewReader("")
	}
	req, err := http.NewRequestWithContext(ctx, spec.Method, spec.URL, bodyReader)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", e.userAgent)
	for k, v := range spec.Headers {
		req.Header.Set(k, v)
	}
	if jar != nil && req.Header.Get("Cookie") == "" {
		if ck := jar.GetCookieHeader(spec.URL); ck != "" {
			req.Header.Set("Cookie", ck)
		}
	}

	resp, raw, err := security.Fetch(ctx, e.httpClient, req, e.maxHTMLBytes)
	if err != nil {
		return "", "", err
	}
	if jar != nil {
		jar.SetFromHeader(spec.URL, resp.Header)
		if resp.Request != nil && resp.Request.URL != nil {
			jar.SetFromHeader(resp.Request.URL.String(), resp.Header)
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("upstream status %d for %s", resp.StatusCode, spec.URL)
	}
	finalURL := spec.URL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	enc := detectResponseCharset(resp.Header.Get("Content-Type"), spec.Charset, raw)
	decoded, err := txt.Decode(raw, enc)
	if err != nil && decoded == "" {
		return "", "", err
	}
	return decoded, finalURL, nil
}

var metaCharsetRe = regexp.MustCompile(`(?i)<meta[^>]+charset=["']?([a-zA-Z0-9_\-]+)`)

func detectResponseCharset(contentType, hintCharset string, body []byte) string {
	if norm := txt.NormalizeEncoding(hintCharset); norm != "" && strings.TrimSpace(hintCharset) != "" {
		return norm
	}
	ct := strings.ToLower(contentType)
	if idx := strings.Index(ct, "charset="); idx >= 0 {
		cs := strings.Trim(ct[idx+8:], ` "'`)
		cs, _, _ = strings.Cut(cs, ";")
		if norm := txt.NormalizeEncoding(cs); norm != "" {
			return norm
		}
	}
	sample := body
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	if m := metaCharsetRe.FindSubmatch(sample); len(m) == 2 {
		if norm := txt.NormalizeEncoding(string(m[1])); norm != "" {
			return norm
		}
	}
	enc, _ := txt.DetectEncoding(body)
	return enc
}

// SearchOutcome represents the completion of searching a single book source.
type SearchOutcome struct {
	SourceID   int64
	SourceName string
	Items      []SearchResult
	Err        string
}

// SearchStream queries all provided sources concurrently, invoking onOutcome as each finishes,
// returning once all sources complete or overall ctx expires (never hangs behind slow sites).
func (e *Engine) SearchStream(ctx context.Context, sources []SourceInput, keyword string, page int, onOutcome func(SearchOutcome)) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || len(sources) == 0 {
		return
	}
	if page <= 0 {
		page = 1
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, maxConcurrentHosts)

	for _, si := range sources {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(si SourceInput) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			sCtx, cancel := context.WithTimeout(ctx, perSourceTimeout)
			defer cancel()
			items, err := e.SearchOne(sCtx, si, keyword, page)
			if err != nil {
				if onOutcome != nil {
					onOutcome(SearchOutcome{SourceID: si.ID, SourceName: si.Name, Err: fmt.Sprintf("%s: %v", si.Name, err)})
				}
				return
			}
			if onOutcome != nil {
				onOutcome(SearchOutcome{SourceID: si.ID, SourceName: si.Name, Items: items})
			}
		}(si)
	}
	wg.Wait()
}

// Search queries all provided sources concurrently for keyword within a bounded aggregate deadline.
func (e *Engine) Search(ctx context.Context, sources []SourceInput, keyword string, page int) ([]SearchResult, []string) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || len(sources) == 0 {
		return []SearchResult{}, nil
	}
	sCtx, cancel := context.WithTimeout(ctx, searchTotalBudget)
	defer cancel()

	var mu sync.Mutex
	results := make([]SearchResult, 0)
	var errs []string

	e.SearchStream(sCtx, sources, keyword, page, func(o SearchOutcome) {
		mu.Lock()
		defer mu.Unlock()
		if len(o.Items) > 0 {
			results = append(results, o.Items...)
		}
		if o.Err != "" {
			errs = append(errs, o.Err)
		}
	})
	SortSearchResults(results, keyword)
	return results, errs
}

var fanficMarkers = []string{"之", "：", ":", "开局", "穿越", "重生", "签到", "系统", "同人", "无限", "我在", "从"}

func normalizeSearchTerm(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	replacer := strings.NewReplacer("《", "", "》", "", " ", "", "　", "", "\t", "")
	return replacer.Replace(s)
}

// SearchRelevanceScore scores a search result against keyword so exact original works
// rank above derivative/fanfic titles (e.g. "吞噬星空" above "吞噬星空之……").
func SearchRelevanceScore(r SearchResult, keyword string) int {
	q := normalizeSearchTerm(keyword)
	if q == "" {
		return 0
	}
	title := normalizeSearchTerm(r.Title)
	author := normalizeSearchTerm(r.Author)
	qLen := utf8.RuneCountInString(q)
	tLen := utf8.RuneCountInString(title)

	score := 0
	switch {
	case title == q:
		score = 1000
	case author == q:
		score = 600
	case strings.HasPrefix(title, q):
		score = 320 - min(220, max(0, tLen-qLen)*8)
		rest := strings.TrimPrefix(title, q)
		for _, m := range fanficMarkers {
			if strings.Contains(rest, m) {
				score -= 120
				break
			}
		}
	case strings.Contains(title, q):
		score = 180 - min(140, max(0, tLen-qLen)*4)
		for _, m := range fanficMarkers {
			if strings.Contains(title, m) && !strings.Contains(q, m) {
				score -= 80
				break
			}
		}
	case strings.Contains(author, q):
		score = 120
	}

	if strings.TrimSpace(r.Author) != "" {
		score += 10
	}
	if strings.TrimSpace(r.CoverURL) != "" {
		score += 5
	}
	if strings.TrimSpace(r.LatestChapter) != "" {
		score += 5
	}
	return score
}

// SortSearchResults orders results by relevance descending, then shorter titles first.
func SortSearchResults(results []SearchResult, keyword string) {
	if len(results) <= 1 || strings.TrimSpace(keyword) == "" {
		return
	}
	sort.SliceStable(results, func(i, j int) bool {
		si := SearchRelevanceScore(results[i], keyword)
		sj := SearchRelevanceScore(results[j], keyword)
		if si != sj {
			return si > sj
		}
		li := utf8.RuneCountInString(results[i].Title)
		lj := utf8.RuneCountInString(results[j].Title)
		if li != lj {
			return li < lj
		}
		return results[i].SourceID < results[j].SourceID
	})
}

// SearchOne runs a search against a single Legado source (with sandboxed JS support).
func (e *Engine) SearchOne(ctx context.Context, si SourceInput, keyword string, page int) ([]SearchResult, error) {
	src := si.Source
	if strings.TrimSpace(src.SearchURL) == "" {
		return nil, fmt.Errorf("missing searchUrl")
	}
	jar := e.jarFor(src.BookSourceURL)
	jc := NewJSContext(ctx, e, src, jar)

	spec, err := jc.EvalURLTemplate(src.BookSourceURL, src.SearchURL, keyword, page, string(src.Header))
	if err != nil {
		return nil, err
	}
	body, finalURL, err := e.doFetchWithJar(ctx, spec, jar)
	if err != nil {
		return nil, err
	}
	doc := NewDocNode(body, finalURL)
	jc.setDoc(doc)

	nodes := jc.EvalListJS(doc, src.RuleSearch.BookList)
	out := make([]SearchResult, 0, len(nodes))
	for _, n := range nodes {
		title := jc.EvalStringJS(n, src.RuleSearch.Name, false)
		author := jc.EvalStringJS(n, src.RuleSearch.Author, false)
		jc.setBookField("name", title)
		jc.setBookField("author", author)
		bookURL := jc.EvalStringJS(n, src.RuleSearch.BookURL, true)
		if title == "" {
			continue
		}
		if bookURL == "" {
			bookURL = finalURL
		}
		jc.setBookField("bookUrl", bookURL)
		out = append(out, SearchResult{
			SourceID:      si.ID,
			SourceName:    si.Name,
			Title:         title,
			Author:        author,
			Intro:         jc.EvalStringJS(n, src.RuleSearch.Intro, false),
			Kind:          jc.EvalStringJS(n, src.RuleSearch.Kind, false),
			LatestChapter: jc.EvalStringJS(n, src.RuleSearch.LastChapter, false),
			CoverURL:      jc.EvalStringJS(n, src.RuleSearch.CoverURL, true),
			BookURL:       bookURL,
		})
		if len(out) >= 30 {
			break
		}
	}
	return out, nil
}

// GetBookInfo fetches and parses book metadata and TOC URL.
func (e *Engine) GetBookInfo(ctx context.Context, src BookSource, bookURL string) (*BookInfo, error) {
	jar := e.jarFor(src.BookSourceURL)
	jc := NewJSContext(ctx, e, src, jar)
	jc.setBookField("bookUrl", bookURL)

	spec, err := jc.EvalURLTemplate(src.BookSourceURL, bookURL, "", 1, string(src.Header))
	if err != nil {
		return nil, err
	}
	body, finalURL, err := e.doFetchWithJar(ctx, spec, jar)
	if err != nil {
		return nil, err
	}
	doc := NewDocNode(body, finalURL)
	jc.setDoc(doc)
	if strings.TrimSpace(src.RuleBookInfo.Init) != "" {
		if nodes := jc.EvalListJS(doc, src.RuleBookInfo.Init); len(nodes) > 0 {
			doc = nodes[0]
			jc.setDoc(doc)
		}
	}
	title := jc.EvalStringJS(doc, src.RuleBookInfo.Name, false)
	author := jc.EvalStringJS(doc, src.RuleBookInfo.Author, false)
	jc.setBookField("name", title)
	jc.setBookField("author", author)

	tocURL := jc.EvalStringJS(doc, src.RuleBookInfo.TocURL, true)
	if tocURL == "" {
		tocURL = finalURL
	}
	return &BookInfo{
		Title:         title,
		Author:        author,
		Intro:         jc.EvalStringJS(doc, src.RuleBookInfo.Intro, false),
		LatestChapter: jc.EvalStringJS(doc, src.RuleBookInfo.LastChapter, false),
		CoverURL:      jc.EvalStringJS(doc, src.RuleBookInfo.CoverURL, true),
		TocURL:        tocURL,
	}, nil
}

// GetTOC fetches chapters and follows nextTocUrl pagination with cycle detection.
func (e *Engine) GetTOC(ctx context.Context, src BookSource, tocURL string) ([]TocItem, error) {
	jar := e.jarFor(src.BookSourceURL)
	jc := NewJSContext(ctx, e, src, jar)
	jc.setBookField("tocUrl", tocURL)

	visited := map[string]bool{}
	current := tocURL
	out := make([]TocItem, 0)

	for page := 0; page < maxTocPages && current != ""; page++ {
		if visited[current] {
			break
		}
		visited[current] = true

		spec, err := jc.EvalURLTemplate(src.BookSourceURL, current, "", page+1, string(src.Header))
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		body, finalURL, err := e.doFetchWithJar(ctx, spec, jar)
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		doc := NewDocNode(body, finalURL)
		jc.setDoc(doc)
		if pre := strings.TrimSpace(src.RuleToc.PreUpdateJS); pre != "" {
			if outVal, err := jc.evalJS(pre, body, doc); err == nil {
				if s, ok := outVal.(string); ok && strings.TrimSpace(s) != "" {
					doc = NewDocNode(s, finalURL)
					jc.setDoc(doc)
				}
			}
		}

		nodes := jc.EvalListJS(doc, src.RuleToc.ChapterList)
		for _, n := range nodes {
			title := jc.EvalStringJS(n, src.RuleToc.ChapterName, false)
			chURL := jc.EvalStringJS(n, src.RuleToc.ChapterURL, true)
			if title == "" {
				continue
			}
			if chURL == "" {
				chURL = finalURL
			}
			out = append(out, TocItem{Title: title, URL: chURL})
		}

		nextURL := ""
		if strings.TrimSpace(src.RuleToc.NextTocURL) != "" {
			nextURL = jc.EvalStringJS(doc, src.RuleToc.NextTocURL, true)
		}
		if nextURL == "" || visited[nextURL] {
			break
		}
		current = nextURL
	}
	return out, nil
}

// GetContent fetches chapter text (following nextContentUrl), cleans HTML, and applies purify rules.
func (e *Engine) GetContent(ctx context.Context, src BookSource, chapterURL string, purifyRules []PurifyRuleRecordInput) ([]string, error) {
	jar := e.jarFor(src.BookSourceURL)
	jc := NewJSContext(ctx, e, src, jar)

	visited := map[string]bool{}
	current := chapterURL
	var allParas []string

	for page := 0; page < maxContentPages && current != ""; page++ {
		if visited[current] {
			break
		}
		visited[current] = true

		spec, err := jc.EvalURLTemplate(src.BookSourceURL, current, "", page+1, string(src.Header))
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		body, finalURL, err := e.doFetchWithJar(ctx, spec, jar)
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break
		}
		doc := NewDocNode(body, finalURL)
		jc.setDoc(doc)
		rawContent := jc.EvalStringJS(doc, src.RuleContent.Content, false)
		paras := CleanContentHTML(rawContent)

		// Apply source-level replaceRegex (supports `##pat##rep` lines and @js:/<js> rules).
		for i, p := range paras {
			p = applySourceReplaceRegexJS(jc, doc, p, src.RuleContent.ReplaceRegex)
			p = ApplyPurify(p, purifyRules, false)
			paras[i] = strings.TrimSpace(p)
		}
		for _, p := range paras {
			if p != "" {
				allParas = append(allParas, p)
			}
		}

		nextURL := ""
		if strings.TrimSpace(src.RuleContent.NextContentURL) != "" {
			nextURL = jc.EvalStringJS(doc, src.RuleContent.NextContentURL, true)
		}
		if nextURL == "" || visited[nextURL] {
			break
		}
		current = nextURL
	}
	return allParas, nil
}

func applySourceReplaceRegexJS(jc *JSContext, doc *DocNode, text, rule string) string {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return text
	}
	if strings.Contains(strings.ToLower(rule), "@js:") || strings.Contains(strings.ToLower(rule), "<js>") {
		out := text
		segs := splitRuleJS(rule)
		for _, seg := range segs {
			if seg.isJS {
				if v, err := jc.evalJS(seg.body, out, doc); err == nil {
					out = valueToString(v)
				}
			} else {
				out = applySourceReplaceRegex(out, seg.body)
			}
		}
		return out
	}
	return applySourceReplaceRegex(text, rule)
}

func applySourceReplaceRegex(text, rule string) string {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return text
	}
	for _, line := range strings.Split(rule, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "##") {
			_, pat, rep, _ := splitRegexSuffix("x" + line)
			if re, err := regexp.Compile(pat); err == nil {
				text = re.ReplaceAllString(text, rep)
			}
		}
	}
	return text
}

// TestSource runs a step-by-step diagnostic (search -> info -> toc -> chapter 1).
func (e *Engine) TestSource(ctx context.Context, si SourceInput, keyword string) []DiagnosticStep {
	if strings.TrimSpace(keyword) == "" {
		keyword = "凡人"
	}
	steps := make([]DiagnosticStep, 0, 4)

	t0 := time.Now()
	results, err := e.SearchOne(ctx, si, keyword, 1)
	if err != nil {
		steps = append(steps, DiagnosticStep{Step: "search", OK: false, DurationMS: time.Since(t0).Milliseconds(), Error: err.Error()})
		return steps
	}
	if len(results) == 0 {
		steps = append(steps, DiagnosticStep{Step: "search", OK: false, DurationMS: time.Since(t0).Milliseconds(), Error: "no search results"})
		return steps
	}
	steps = append(steps, DiagnosticStep{Step: "search", OK: true, DurationMS: time.Since(t0).Milliseconds(), Summary: fmt.Sprintf("matched %d books (first: %s)", len(results), results[0].Title)})

	t1 := time.Now()
	info, err := e.GetBookInfo(ctx, si.Source, results[0].BookURL)
	if err != nil {
		steps = append(steps, DiagnosticStep{Step: "info", OK: false, DurationMS: time.Since(t1).Milliseconds(), Error: err.Error()})
		return steps
	}
	tocURL := info.TocURL
	if tocURL == "" {
		tocURL = results[0].BookURL
	}
	steps = append(steps, DiagnosticStep{Step: "info", OK: true, DurationMS: time.Since(t1).Milliseconds(), Summary: fmt.Sprintf("title=%s toc=%s", info.Title, tocURL)})

	t2 := time.Now()
	toc, err := e.GetTOC(ctx, si.Source, tocURL)
	if err != nil || len(toc) == 0 {
		msg := "empty toc"
		if err != nil {
			msg = err.Error()
		}
		steps = append(steps, DiagnosticStep{Step: "toc", OK: false, DurationMS: time.Since(t2).Milliseconds(), Error: msg})
		return steps
	}
	steps = append(steps, DiagnosticStep{Step: "toc", OK: true, DurationMS: time.Since(t2).Milliseconds(), Summary: fmt.Sprintf("%d chapters (first: %s)", len(toc), toc[0].Title)})

	t3 := time.Now()
	paras, err := e.GetContent(ctx, si.Source, toc[0].URL, nil)
	if err != nil || len(paras) == 0 {
		msg := "empty content"
		if err != nil {
			msg = err.Error()
		}
		steps = append(steps, DiagnosticStep{Step: "content", OK: false, DurationMS: time.Since(t3).Milliseconds(), Error: msg})
		return steps
	}
	steps = append(steps, DiagnosticStep{Step: "content", OK: true, DurationMS: time.Since(t3).Milliseconds(), Summary: fmt.Sprintf("%d paragraphs", len(paras))})
	return steps
}
