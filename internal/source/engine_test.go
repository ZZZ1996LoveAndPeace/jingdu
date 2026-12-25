package source

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"reader-tool/internal/security"
)

func toGBK(t *testing.T, s string) []byte {
	t.Helper()
	b, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSourceFullPipelineAndSSRFBlock(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST search")
		}
		w.Header().Set("Content-Type", "text/html; charset=gbk")
		_, _ = w.Write(toGBK(t, `<div class="res"><div class="book"><a href="/book/1">测试仙侠</a><span>作者甲</span></div></div>`))
	})
	mux.HandleFunc("/book/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<h1>测试仙侠</h1><div class="author">作者甲</div><div class="intro">一段修仙故事</div><a class="toc-link" href="/toc/1">目录</a>`))
	})
	mux.HandleFunc("/toc/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<ul class="chs"><li><a href="/ch/1">第一章 灵根</a></li></ul><a class="next" href="/toc/2">下一页</a>`))
	})
	mux.HandleFunc("/toc/2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<ul class="chs"><li><a href="/ch/2">第二章 筑基</a></li></ul>`))
	})
	mux.HandleFunc("/ch/1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<div id="content"><p>少年盘膝而坐。</p><p>【广告请忽略】</p></div><a class="next-c" href="/ch/1_2">下页</a>`))
	})
	mux.HandleFunc("/ch/1_2", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<div id="content"><p>体内灵气涌动。</p></div>`))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	src := BookSource{
		BookSourceURL:  srv.URL,
		BookSourceName: "Mock Novel",
		SearchURL:      `/search,{"method":"POST","body":"kw={{key}}&p={{page}}","charset":"GBK"}`,
		RuleSearch: SearchRule{
			BookList: "class.book",
			Name:     "tag.a.0@text",
			Author:   "tag.span.0@text",
			BookURL:  "tag.a.0@href",
		},
		RuleBookInfo: BookInfoRule{
			Name:   "tag.h1@text",
			Author: "class.author@text",
			Intro:  "class.intro@text",
			TocURL: "class.toc-link@href",
		},
		RuleToc: TocRule{
			ChapterList: "class.chs@tag.li",
			ChapterName: "tag.a@text",
			ChapterURL:  "tag.a@href",
			NextTocURL:  "class.next@href",
		},
		RuleContent: ContentRule{
			Content:        "id.content@html",
			NextContentURL: "class.next-c@href",
		},
	}

	// 1. Test full pipeline with test-only client.
	engTest := NewTestEngine(security.NewUnsafeTestClient(5 * time.Second))
	ctx := context.Background()

	res, errs := engTest.Search(ctx, []SourceInput{{ID: 1, Name: src.BookSourceName, Source: src}}, "仙侠", 1)
	if len(errs) > 0 || len(res) != 1 || res[0].Title != "测试仙侠" {
		t.Fatalf("Search unexpected res=%+v errs=%v", res, errs)
	}
	info, err := engTest.GetBookInfo(ctx, src, res[0].BookURL)
	if err != nil || info.Title != "测试仙侠" || !strings.HasSuffix(info.TocURL, "/toc/1") {
		t.Fatalf("GetBookInfo unexpected info=%+v err=%v", info, err)
	}
	toc, err := engTest.GetTOC(ctx, src, info.TocURL)
	if err != nil || len(toc) != 2 {
		t.Fatalf("GetTOC expected 2 paginated chapters, got %+v err=%v", toc, err)
	}
	purify := []PurifyRuleRecordInput{{Pattern: `【广告[^】]*】`, Replacement: "", IsRegex: true, ScopeContent: true, Enabled: true}}
	paras, err := engTest.GetContent(ctx, src, toc[0].URL, purify)
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	joined := strings.Join(paras, "|")
	if !strings.Contains(joined, "少年盘膝而坐") || !strings.Contains(joined, "体内灵气涌动") {
		t.Fatalf("expected paginated content, got %q", joined)
	}
	if strings.Contains(joined, "广告") {
		t.Fatalf("expected purify rule to strip ad, got %q", joined)
	}

	// 2. Production Engine MUST reject hitting loopback httptest server (anti-SSRF).
	engProd := NewEngine(true, 5<<20)
	if _, err := engProd.SearchOne(ctx, SourceInput{ID: 1, Name: "Mock", Source: src}, "仙侠", 1); !errors.Is(err, security.ErrSSRFBlocked) {
		t.Fatalf("expected production engine to block loopback with ErrSSRFBlocked, got %v", err)
	}
}
