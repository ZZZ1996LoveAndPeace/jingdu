package txt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

func encodeWith(t *testing.T, s string, name string) []byte {
	t.Helper()
	var tr transform.Transformer
	switch name {
	case EncUTF8:
		return []byte(s)
	case EncGB18030:
		tr = simplifiedchinese.GB18030.NewEncoder()
	case EncBig5:
		tr = traditionalchinese.Big5.NewEncoder()
	case EncUTF16LE:
		tr = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder()
	case EncUTF16BE:
		tr = unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder()
	default:
		t.Fatalf("unknown encoding %s", name)
	}
	out, _, err := transform.Bytes(tr, []byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDetectAndIndexEncodings(t *testing.T) {
	novel := "《示例小说》\n作者：测试作者\n简介：这是一个关于山海和江湖的测试故事。\n\n" +
		"第一章 初入江湖\n少年背着长剑走出山村，风吹过田野，远方的城池隐约可见。\n这是第一段的第二行内容。\n\n" +
		"第二章 风雨客栈\n夜色渐深，客栈里灯火通明，众人各自低头喝茶不语。\n"

	cases := []struct {
		name    string
		enc     string
		content string
		bom     []byte
	}{
		{"utf8", EncUTF8, novel, nil},
		{"utf8-bom", EncUTF8, novel, []byte{0xEF, 0xBB, 0xBF}},
		{"gb18030", EncGB18030, novel, nil},
		{"big5", EncBig5, "第一章 初入江湖\n這是一個為國會發書體點的繁體中文小說測試段落，內容足夠長以區分編碼。\n第二章 風雨客棧\n眾人各自低頭喝茶不語。\n", nil},
		{"utf16le", EncUTF16LE, novel, nil},
		{"utf16be", EncUTF16BE, novel, nil},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := append(tc.bom, encodeWith(t, tc.content, tc.enc)...)
			path := filepath.Join(dir, tc.name+".txt")
			if err := os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			idx, err := IndexChapters(path, "", "")
			if err != nil {
				t.Fatalf("IndexChapters: %v", err)
			}
			if idx.Encoding != tc.enc {
				t.Errorf("got encoding %s, want %s", idx.Encoding, tc.enc)
			}
			if len(idx.Chapters) < 2 {
				t.Fatalf("expected >= 2 chapters, got %d: %+v", len(idx.Chapters), idx.Chapters)
			}
			last := idx.Chapters[len(idx.Chapters)-1]
			paras, err := ReadChapter(path, idx.Encoding, last.StartOffset, last.EndOffset)
			if err != nil {
				t.Fatalf("ReadChapter: %v", err)
			}
			joined := strings.Join(paras, "\n")
			if !strings.Contains(joined, "第二章") {
				t.Errorf("expected chapter 2 content, got %q", joined)
			}
		})
	}
}

func TestFallbackChunkingAndCustomRegex(t *testing.T) {
	dir := t.TempDir()
	// No chapter headings -> fallback chunks.
	big := strings.Repeat("这是一段没有章节标题的长文本，用来验证按字节边界自动分段功能。\n", 600)
	p1 := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(p1, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := IndexChapters(p1, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Chapters) < 2 {
		t.Fatalf("expected fallback chunks >= 2, got %d", len(idx.Chapters))
	}

	// Custom regex.
	custom := "###START1###\nhello one\n###START2###\nhello two\n"
	p2 := filepath.Join(dir, "custom.txt")
	if err := os.WriteFile(p2, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	idx2, err := IndexChapters(p2, "UTF-8", `^###START\d+###$`)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx2.Chapters) != 2 {
		t.Fatalf("expected 2 custom chapters, got %d", len(idx2.Chapters))
	}

	// SearchInFile.
	hits, err := SearchInFile(p2, "UTF-8", idx2.Chapters, "two", 10)
	if err != nil || len(hits) != 1 || hits[0].ChapterIndex != 1 {
		t.Fatalf("SearchInFile unexpected hits=%+v err=%v", hits, err)
	}
}

func TestSplitOversizedChapters(t *testing.T) {
	dir := t.TempDir()
	line := "这是一个很长的章节正文段落，用于验证超大章节会被自动按行边界切分，避免移动端单章数兆加载卡顿。\n"
	// ~150KB chapter 1 + small chapter 2.
	body1 := strings.Repeat(line, 1100)
	full := "第一章 巨长章节\n" + body1 + "第二章 正常短章\n这是第二章的正常短文本。\n"
	p := filepath.Join(dir, "huge.txt")
	if err := os.WriteFile(p, []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}

	idx, err := IndexChapters(p, "UTF-8", "")
	if err != nil {
		t.Fatalf("IndexChapters: %v", err)
	}
	if len(idx.Chapters) < 4 {
		t.Fatalf("expected oversized chapter to be split into >= 3 parts + ch2, got %d", len(idx.Chapters))
	}
	for i, ch := range idx.Chapters {
		sz := ch.EndOffset - ch.StartOffset
		if sz > MaxChapterBytes {
			t.Fatalf("chapter %d (%q) still oversized: %d > %d", i, ch.Title, sz, MaxChapterBytes)
		}
	}
	if !strings.Contains(idx.Chapters[0].Title, "（1/") {
		t.Errorf("expected split suffix on ch0 title, got %q", idx.Chapters[0].Title)
	}
	last := idx.Chapters[len(idx.Chapters)-1]
	if last.Title != "第二章 正常短章" {
		t.Errorf("expected unsplit short chapter title preserved, got %q", last.Title)
	}
}
