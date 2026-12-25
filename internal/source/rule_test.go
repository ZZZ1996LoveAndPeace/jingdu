package source

import (
	"slices"
	"testing"
)

func TestAnalyzeSupport(t *testing.T) {
	good := BookSource{
		BookSourceURL:  "https://novel.example",
		BookSourceName: "Clean Source",
		SearchURL:      "/search?q={{key}}&p={{page}}",
		RuleSearch: SearchRule{
			BookList: "class.item",
			Name:     "tag.a.0@text",
			BookURL:  "tag.a.0@href",
		},
	}
	ok, reasons := AnalyzeSupport(good)
	if !ok || len(reasons) != 0 {
		t.Fatalf("expected good source supported, got ok=%v reasons=%v", ok, reasons)
	}

	// Pure JS rules are now supported in the Goja sandbox.
	jsSrc := good
	jsSrc.RuleSearch.BookURL = "@js:result.replace('a','b')"
	ok, reasons = AnalyzeSupport(jsSrc)
	if !ok || len(reasons) != 0 {
		t.Fatalf("expected sandboxed JS source supported, got ok=%v reasons=%v", ok, reasons)
	}

	// Interactive browser/CAPTCHA and arbitrary Packages.* remain unsupported.
	browserSrc := good
	browserSrc.RuleContent.Content = "<js>java.startBrowserAwait(baseUrl,'验证')</js>"
	ok, reasons = AnalyzeSupport(browserSrc)
	if ok || !slices.Contains(reasons, "requires_webview") {
		t.Fatalf("expected requires_webview for startBrowserAwait, got ok=%v reasons=%v", ok, reasons)
	}

	pkgSrc := good
	pkgSrc.RuleContent.Content = "@js:Packages.java.lang.Runtime.getRuntime()"
	ok, reasons = AnalyzeSupport(pkgSrc)
	if ok || !slices.Contains(reasons, "unsupported_java_pkg") {
		t.Fatalf("expected unsupported_java_pkg, got ok=%v reasons=%v", ok, reasons)
	}

	webviewSrc := good
	webviewSrc.SearchURL = `/search?q={{key}},{"webView":true}`
	ok, reasons = AnalyzeSupport(webviewSrc)
	if ok || !slices.Contains(reasons, "requires_webview") {
		t.Fatalf("expected requires_webview, got ok=%v reasons=%v", ok, reasons)
	}

	loginSrc := good
	loginSrc.LoginURL = "https://novel.example/login"
	ok, reasons = AnalyzeSupport(loginSrc)
	if ok || !slices.Contains(reasons, "requires_login") {
		t.Fatalf("expected requires_login, got ok=%v reasons=%v", ok, reasons)
	}

	audioSrc := good
	audioSrc.BookSourceType = 1
	ok, reasons = AnalyzeSupport(audioSrc)
	if ok || !slices.Contains(reasons, "non_text_source") {
		t.Fatalf("expected non_text_source, got ok=%v reasons=%v", ok, reasons)
	}
}

func TestRuleEvaluatorModes(t *testing.T) {
	sampleHTML := `<html><body>
<div class="list">
  <div class="item"><a href="/book/1">书名一</a><span class="author">作者：张三</span></div>
  <div class="item"><a href="/book/2">书名二</a><span class="author">作者：李四</span></div>
</div>
<ul class="toc">
  <li class="header">目录</li>
  <li><a href="/ch/1">第一章</a></li>
  <li><a href="/ch/2">第二章</a></li>
</ul>
</body></html>`
	doc := NewDocNode(sampleHTML, "https://novel.example")

	// Legado CSS shorthand list + regex replace + URL resolution.
	items := EvalList(doc, "class.item")
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if got := EvalString(items[0], "tag.a.0@text", false); got != "书名一" {
		t.Errorf("got name %q, want 书名一", got)
	}
	if got := EvalString(items[0], "tag.a.0@href", true); got != "https://novel.example/book/1" {
		t.Errorf("got url %q", got)
	}
	if got := EvalString(items[0], "class.author@text##作者：##", false); got != "张三" {
		t.Errorf("regex replace got %q, want 张三", got)
	}

	// Exclude index !0.
	chs := EvalList(doc, "class.toc@tag.li!0")
	if len(chs) != 2 {
		t.Fatalf("expected 2 chapters after !0 exclude, got %d", len(chs))
	}
	if got := EvalString(chs[1], "a@text", false); got != "第二章" {
		t.Errorf("expected 第二章, got %q", got)
	}

	// Combinator || fallback & && concat.
	if got := EvalString(items[0], "class.missing@text||class.author@text", false); got != "作者：张三" {
		t.Errorf("fallback got %q", got)
	}
	if got := EvalString(items[0], "tag.a@text&&class.author@text", false); got != "书名一\n作者：张三" {
		t.Errorf("concat got %q", got)
	}

	// XPath.
	if got := EvalString(doc, "//div[@class='item'][2]/a", false); got != "书名二" {
		t.Errorf("xpath got %q", got)
	}

	// JSONPath.
	jsonDoc := NewDocNode(`{"data":{"books":[{"name":"星辰变","url":"/b/9"}]}}`, "https://api.example")
	jList := EvalList(jsonDoc, "$.data.books")
	if len(jList) != 1 {
		t.Fatalf("json list got %d", len(jList))
	}
	if got := EvalString(jList[0], "$.name", false); got != "星辰变" {
		t.Errorf("json name got %q", got)
	}
	if got := EvalString(jList[0], "$.url", true); got != "https://api.example/b/9" {
		t.Errorf("json url got %q", got)
	}
}

func TestSortSearchResultsRelevance(t *testing.T) {
	items := []SearchResult{
		{SourceID: 1, Title: "吞噬星空之开局签到帝经", Author: "甲"},
		{SourceID: 2, Title: "我在吞噬星空当神豪", Author: "乙"},
		{SourceID: 3, Title: "吞噬星空之唯一玩家", Author: "丙"},
		{SourceID: 4, Title: "吞噬星空", Author: "我吃西红柿", CoverURL: "https://x/c.jpg", LatestChapter: "结局"},
		{SourceID: 5, Title: "《吞噬星空》", Author: "我吃西红柿"},
	}
	SortSearchResults(items, "吞噬星空")
	if items[0].Title != "吞噬星空" {
		t.Fatalf("expected exact original title first, got %q (order: %+v)", items[0].Title, items)
	}
	if items[1].Title != "《吞噬星空》" {
		t.Fatalf("expected quoted exact title second, got %q", items[1].Title)
	}
}
