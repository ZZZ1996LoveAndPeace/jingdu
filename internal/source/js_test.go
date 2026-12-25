package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"reader-tool/internal/security"
)

func TestJSRuntimeRuleChainsAndHelpers(t *testing.T) {
	htmlBody := `<html><body>
		<div class="item"><a href="/book/12345.htm">星河录</a><span class="kind">30</span></div>
	</body></html>`
	doc := NewDocNode(htmlBody, "https://novel.example")
	src := BookSource{BookSourceURL: "https://novel.example", BookSourceName: "JS Test"}
	jc := NewJSContext(context.Background(), nil, src, NewCookieJar())

	// @js: chained after CSS selector
	if got := jc.EvalStringJS(doc, `class.kind@text@js:result.replace(/30/,"连载")`, false); got != "连载" {
		t.Fatalf("expected 连载, got %q", got)
	}

	// <js>...</js> block transforming baseUrl
	if got := jc.EvalStringJS(doc, `<js>baseUrl.replace('novel','m.novel')+'/toc'</js>`, false); got != "https://m.novel.example/toc" {
		t.Fatalf("unexpected <js> output: %q", got)
	}

	// Single-quoted searchUrl options with GBK charset
	spec, err := jc.EvalURLTemplate("https://novel.example", "/search.php,{'charset':'gbk','method':'POST','body':'searchkey={{key}}&p={{page}}'}", "测试", 2, "{'User-Agent':'TestUA'}")
	if err != nil {
		t.Fatalf("EvalURLTemplate single quotes failed: %v", err)
	}
	if spec.Method != http.MethodPost || spec.Headers["User-Agent"] != "TestUA" || !strings.Contains(spec.Body, "p=2") {
		t.Fatalf("unexpected spec: %+v", spec)
	}

	// Leading cookie.removeCookie mustache + JSON object body
	spec2, err := jc.EvalURLTemplate("https://api.example", "{{cookie.removeCookie(source.getKey())}}\n/v1/search,{\n\"method\":\"post\",\n\"body\":{\"keyword\":\"{{key}}\",\"page\":{{page}}}\n}", "凡人", 1, "")
	if err != nil {
		t.Fatalf("EvalURLTemplate leading cookie mustache failed: %v", err)
	}
	if !strings.Contains(spec2.URL, "/v1/search") || !strings.Contains(spec2.Body, "凡人") {
		t.Fatalf("unexpected spec2: %+v", spec2)
	}

	// Helpers: md5, base64, put/get, org.jsoup.Jsoup.parse
	if got := jc.EvalStringJS(doc, `@js:java.put('k','v123');java.get('k')+'|'+java.base64Decode(java.base64Encode('ok'))+'|'+java.md5Encode('abc').slice(0,6)`, false); got != "v123|ok|900150" {
		t.Fatalf("unexpected helper output: %q", got)
	}
	if got := jc.EvalStringJS(doc, `@js:org.jsoup.Jsoup.parse('<input name="_token" value="xyz99">').select('input[name=_token]').attr('value')`, false); got != "xyz99" {
		t.Fatalf("jsoup shim failed: %q", got)
	}

	// JSONPath mustache interpolation
	jdoc := NewDocNode(`{"book_id":42,"status":"50"}`, "https://api.example")
	if got := jc.EvalStringJS(jdoc, `/novels/api/book/{{$.book_id}}`, true); got != "https://api.example/novels/api/book/42" {
		t.Fatalf("jsonpath mustache failed: %q", got)
	}

	// Infinite loop MUST time out cleanly instead of hanging.
	start := time.Now()
	if _, err := jc.evalJS(`while(true){}`, "", doc); err == nil {
		t.Fatalf("expected timeout error on infinite JS loop")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("JS timeout took too long: %v", time.Since(start))
	}
}

func TestJSFullPipelineAndSSRFBlock(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "tok42", Path: "/"})
		_, _ = w.Write([]byte(`<input name="_token" value="csrf77">`))
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") != "csrf77" {
			http.Error(w, "missing token", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"list":[{"id":99,"name":"JS仙侠","author":"作者"}]}}`))
	})
	mux.HandleFunc("/book/99", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"title":"JS仙侠","author":"作者","toc":"/toc/99"}`))
	})
	mux.HandleFunc("/toc/99", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"title":"第1章","url":"/ch/1"}]`))
	})
	mux.HandleFunc("/ch/1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<div id="c">你好，JS书源！[广告]</div>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	src := BookSource{
		BookSourceURL:  srv.URL,
		BookSourceName: "JS Mock",
		SearchURL: `@js:
var html = java.ajax(baseUrl + '/token');
var tk = org.jsoup.Jsoup.parse(html).select('input[name=_token]').attr('value');
baseUrl + '/search?t=' + tk + '&q={{key}}';`,
		RuleSearch: SearchRule{
			BookList: "$.data.list",
			Name:     "$.name",
			Author:   "$.author",
			BookURL:  "/book/{{$.id}}",
		},
		RuleBookInfo: BookInfoRule{
			Name:   "$.title",
			Author: "$.author",
			TocURL: "$.toc",
		},
		RuleToc: TocRule{
			ChapterList: "$[*]",
			ChapterName: "$.title",
			ChapterURL:  "$.url",
		},
		RuleContent: ContentRule{
			Content:      "id.c@text",
			ReplaceRegex: `@js:result.replace(/\[广告\]/g,'')`,
		},
	}

	engTest := NewTestEngine(security.NewUnsafeTestClient(5 * time.Second))
	ctx := context.Background()
	res, errs := engTest.Search(ctx, []SourceInput{{ID: 1, Name: src.BookSourceName, Source: src}}, "仙侠", 1)
	if len(errs) > 0 || len(res) != 1 || res[0].Title != "JS仙侠" {
		t.Fatalf("JS search failed: res=%+v errs=%v", res, errs)
	}
	info, err := engTest.GetBookInfo(ctx, src, res[0].BookURL)
	if err != nil || !strings.HasSuffix(info.TocURL, "/toc/99") {
		t.Fatalf("JS info failed: %+v err=%v", info, err)
	}
	toc, err := engTest.GetTOC(ctx, src, info.TocURL)
	if err != nil || len(toc) != 1 {
		t.Fatalf("JS toc failed: %+v err=%v", toc, err)
	}
	paras, err := engTest.GetContent(ctx, src, toc[0].URL, nil)
	if err != nil || len(paras) != 1 || paras[0] != "你好，JS书源！" {
		t.Fatalf("JS content failed: %+v err=%v", paras, err)
	}

	// Production engine MUST block JS java.ajax targeting loopback (anti-SSRF).
	engProd := NewEngine(true, 5<<20)
	jcProd := NewJSContext(ctx, engProd, src, NewCookieJar())
	if got := jcProd.EvalStringJS(NewDocNode("", srv.URL), `@js:java.ajax(baseUrl + '/token')`, false); got != "" {
		t.Fatalf("expected SSRF-blocked java.ajax to return empty string, got %q", got)
	}
}
