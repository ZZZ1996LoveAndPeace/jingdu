package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// FlexBool accepts JSON booleans, 0/1 numbers, or "true"/"false" strings found in community Legado JSONs.
type FlexBool bool

func (b *FlexBool) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	switch strings.ToLower(s) {
	case "true", "1", `"true"`, `"1"`:
		*b = true
	case "false", "0", "null", `""`, `"false"`, `"0"`:
		*b = false
	default:
		*b = false
	}
	return nil
}

// FlexInt accepts JSON numbers or numeric strings.
type FlexInt int

func (i *FlexInt) UnmarshalJSON(data []byte) error {
	s := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if s == "" || s == "null" {
		*i = 0
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		if f, err2 := strconv.ParseFloat(s, 64); err2 == nil {
			*i = FlexInt(int(f))
			return nil
		}
		*i = 0
		return nil
	}
	*i = FlexInt(n)
	return nil
}

// FlexString accepts JSON strings or marshals nested objects/arrays back to JSON string (e.g. header).
type FlexString string

func (fs *FlexString) UnmarshalJSON(data []byte) error {
	trim := bytes.TrimSpace(data)
	if len(trim) == 0 || bytes.Equal(trim, []byte("null")) {
		*fs = ""
		return nil
	}
	if trim[0] == '"' {
		var s string
		if err := json.Unmarshal(trim, &s); err != nil {
			return err
		}
		*fs = FlexString(s)
		return nil
	}
	*fs = FlexString(string(trim))
	return nil
}

// BookSource represents a Legado 3.0 book source JSON object.
type BookSource struct {
	BookSourceURL     string       `json:"bookSourceUrl"`
	BookSourceName    string       `json:"bookSourceName"`
	BookSourceGroup   string       `json:"bookSourceGroup,omitempty"`
	BookSourceType    FlexInt      `json:"bookSourceType,omitempty"`
	BookSourceComment string       `json:"bookSourceComment,omitempty"`
	Enabled           FlexBool     `json:"enabled,omitempty"`
	Weight            FlexInt      `json:"weight,omitempty"`
	Header            FlexString   `json:"header,omitempty"`
	LoginURL          string       `json:"loginUrl,omitempty"`
	LoginUI           FlexString   `json:"loginUi,omitempty"`
	LoginCheckJS      string       `json:"loginCheckJs,omitempty"`
	JSLib             string       `json:"jsLib,omitempty"`
	SearchURL         string       `json:"searchUrl,omitempty"`
	ExploreURL        string       `json:"exploreUrl,omitempty"`
	RuleSearch        SearchRule   `json:"ruleSearch,omitempty"`
	RuleBookInfo      BookInfoRule `json:"ruleBookInfo,omitempty"`
	RuleToc           TocRule      `json:"ruleToc,omitempty"`
	RuleContent       ContentRule  `json:"ruleContent,omitempty"`
}

// SearchRule defines Legado search extraction rules.
type SearchRule struct {
	BookList    string `json:"bookList,omitempty"`
	Name        string `json:"name,omitempty"`
	Author      string `json:"author,omitempty"`
	Intro       string `json:"intro,omitempty"`
	Kind        string `json:"kind,omitempty"`
	LastChapter string `json:"lastChapter,omitempty"`
	CoverURL    string `json:"coverUrl,omitempty"`
	BookURL     string `json:"bookUrl,omitempty"`
	WordCount   string `json:"wordCount,omitempty"`
}

// BookInfoRule defines Legado detail-page extraction rules.
type BookInfoRule struct {
	Init        string `json:"init,omitempty"`
	Name        string `json:"name,omitempty"`
	Author      string `json:"author,omitempty"`
	Intro       string `json:"intro,omitempty"`
	Kind        string `json:"kind,omitempty"`
	LastChapter string `json:"lastChapter,omitempty"`
	CoverURL    string `json:"coverUrl,omitempty"`
	TocURL      string `json:"tocUrl,omitempty"`
}

// TocRule defines Legado chapter list extraction rules.
type TocRule struct {
	PreUpdateJS string `json:"preUpdateJs,omitempty"`
	ChapterList string `json:"chapterList,omitempty"`
	ChapterName string `json:"chapterName,omitempty"`
	ChapterURL  string `json:"chapterUrl,omitempty"`
	NextTocURL  string `json:"nextTocUrl,omitempty"`
	IsVIP       string `json:"isVip,omitempty"`
}

// ContentRule defines Legado chapter body extraction rules.
type ContentRule struct {
	Content        string `json:"content,omitempty"`
	NextContentURL string `json:"nextContentUrl,omitempty"`
	ReplaceRegex   string `json:"replaceRegex,omitempty"`
	WebJS          string `json:"webJs,omitempty"`
	SourceRegex    string `json:"sourceRegex,omitempty"`
}

// ParsedSource pairs a decoded BookSource with its original raw JSON and compatibility check result.
type ParsedSource struct {
	Source             BookSource
	RawJSON            string
	Supported          bool
	UnsupportedReasons []string
}

// ParseSourcesJSON parses either a single Legado JSON object or a JSON array of sources.
func ParseSourcesJSON(data []byte) ([]ParsedSource, error) {
	trimmed := bytes.TrimSpace(data)
	// Strip UTF-8 BOM if present.
	trimmed = bytes.TrimPrefix(trimmed, []byte{0xEF, 0xBB, 0xBF})
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty book source json")
	}

	var rawItems []json.RawMessage
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, fmt.Errorf("invalid source array json: %w", err)
		}
	case '{':
		rawItems = []json.RawMessage{trimmed}
	default:
		return nil, fmt.Errorf("expected JSON object or array")
	}

	out := make([]ParsedSource, 0, len(rawItems))
	for _, raw := range rawItems {
		var src BookSource
		if err := json.Unmarshal(raw, &src); err != nil {
			continue
		}
		src.BookSourceURL = strings.TrimSpace(src.BookSourceURL)
		if src.BookSourceURL == "" {
			continue
		}
		if src.BookSourceName == "" {
			src.BookSourceName = src.BookSourceURL
		}
		supported, reasons := AnalyzeSupport(src)
		out = append(out, ParsedSource{
			Source:             src,
			RawJSON:            string(bytes.TrimSpace(raw)),
			Supported:          supported,
			UnsupportedReasons: reasons,
		})
	}
	return out, nil
}

var (
	webViewOptRe      = regexp.MustCompile(`(?i)"webView"\s*:\s*(?:true|"true")|'\s*webView\s*'\s*:\s*(?:true|'true')`)
	interactiveGateRe = regexp.MustCompile(`startBrowserAwait|startBrowser\(|getVerificationCode`)
	packagesRefRe     = regexp.MustCompile(`\bPackages\.`)
)

// AnalyzeSupport checks whether a Legado book source fits Route C's sandboxed engine
// (including sandboxed Goja JS rules, CSS/XPath/JSONPath/regex). Sources that require
// login, WebView/interactive browser verification, non-text media, or arbitrary Java
// reflection (Packages.*) remain disabled.
func AnalyzeSupport(src BookSource) (bool, []string) {
	reasonSet := map[string]bool{}
	add := func(r string) { reasonSet[r] = true }

	if int(src.BookSourceType) != 0 {
		add("non_text_source")
	}
	if strings.TrimSpace(src.LoginURL) != "" ||
		strings.TrimSpace(string(src.LoginUI)) != "" ||
		strings.TrimSpace(src.LoginCheckJS) != "" {
		add("requires_login")
	}
	if strings.TrimSpace(src.RuleContent.WebJS) != "" {
		add("requires_webview")
	}

	fields := []string{
		string(src.Header),
		src.JSLib,
		src.SearchURL,
		src.RuleSearch.BookList,
		src.RuleSearch.Name,
		src.RuleSearch.Author,
		src.RuleSearch.Intro,
		src.RuleSearch.LastChapter,
		src.RuleSearch.CoverURL,
		src.RuleSearch.BookURL,
		src.RuleBookInfo.Init,
		src.RuleBookInfo.Name,
		src.RuleBookInfo.Author,
		src.RuleBookInfo.Intro,
		src.RuleBookInfo.LastChapter,
		src.RuleBookInfo.CoverURL,
		src.RuleBookInfo.TocURL,
		src.RuleToc.PreUpdateJS,
		src.RuleToc.ChapterList,
		src.RuleToc.ChapterName,
		src.RuleToc.ChapterURL,
		src.RuleToc.NextTocURL,
		src.RuleContent.Content,
		src.RuleContent.NextContentURL,
		src.RuleContent.ReplaceRegex,
	}

	for _, f := range fields {
		if f == "" {
			continue
		}
		if webViewOptRe.MatchString(f) || interactiveGateRe.MatchString(f) {
			add("requires_webview")
		}
		if packagesRefRe.MatchString(f) {
			add("unsupported_java_pkg")
		}
	}

	order := []string{"non_text_source", "requires_login", "requires_webview", "unsupported_java_pkg"}
	reasons := make([]string, 0, len(reasonSet))
	for _, k := range order {
		if reasonSet[k] {
			reasons = append(reasons, k)
		}
	}
	return len(reasons) == 0, reasons
}

// SourceUsesJS reports whether a source definition contains JS blocks or expressions.
func SourceUsesJS(src BookSource) bool {
	if strings.TrimSpace(src.JSLib) != "" || strings.TrimSpace(src.RuleToc.PreUpdateJS) != "" {
		return true
	}
	fields := []string{
		string(src.Header), src.SearchURL,
		src.RuleSearch.BookList, src.RuleSearch.Name, src.RuleSearch.Author, src.RuleSearch.Intro, src.RuleSearch.BookURL, src.RuleSearch.CoverURL,
		src.RuleBookInfo.Init, src.RuleBookInfo.Name, src.RuleBookInfo.Author, src.RuleBookInfo.Intro, src.RuleBookInfo.TocURL, src.RuleBookInfo.CoverURL,
		src.RuleToc.ChapterList, src.RuleToc.ChapterName, src.RuleToc.ChapterURL, src.RuleToc.NextTocURL,
		src.RuleContent.Content, src.RuleContent.NextContentURL, src.RuleContent.ReplaceRegex,
	}
	for _, f := range fields {
		low := strings.ToLower(f)
		if strings.Contains(low, "<js>") || strings.Contains(low, "@js:") || strings.Contains(f, "{{") {
			return true
		}
	}
	return false
}
