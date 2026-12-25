package txt

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ChapterMeta holds the indexed byte slice and title of a TXT chapter.
type ChapterMeta struct {
	Title       string
	Depth       int
	StartOffset int64
	EndOffset   int64
}

// IndexedTXT contains parsed metadata and chapter offset table for a TXT novel.
type IndexedTXT struct {
	Title    string
	Author   string
	Intro    string
	Encoding string
	Chapters []ChapterMeta
}

// SearchHit describes a matching paragraph found inside a TXT file.
type SearchHit struct {
	ChapterIndex   int    `json:"chapter_index"`
	ChapterTitle   string `json:"chapter_title"`
	ParagraphIndex int    `json:"paragraph_index"`
	Snippet        string `json:"snippet"`
}

var defaultChapterPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^(?:正文\s*)?第[0-9零一二三四五六七八九十百千万两〇]+[章节回卷集部篇话](?:\s.*|：.*|:.*|、.*|$)`),
	regexp.MustCompile(`^(?:楔子|序章|序言|序幕|引言|前言|引子|尾声|终章|后记|番外|外传|附录|感言|内容简介)(?:[\s:：·—\-].*|$)`),
	regexp.MustCompile(`^(?i:chapter|volume|part|book|episode|prologue|epilogue)\s+[0-9ivxlcdm]+(?:[\s:.\-].*|$)`),
	regexp.MustCompile(`^卷[0-9零一二三四五六七八九十百千万两〇]+(?:\s.*|$)`),
	regexp.MustCompile(`^[【\[]?第?[0-9零一二三四五六七八九十百千万]+[章节回][】\]]?(?:\s.*|$)`),
}

var (
	authorLineRe = regexp.MustCompile(`^(?:作者|著|Author)[：:\s]+(.+)$`)
	introLineRe  = regexp.MustCompile(`^(?:内容简介|简介|文案)[：:\s]*(.*)$`)
	filenameBookRe = regexp.MustCompile(`《([^》]+)》`)
	filenameAuthRe = regexp.MustCompile(`(?i)[(\[【]?(?:作者[：:\s]*)([^)\]】\-_]+)[)\]】]?$`)
)

const (
	detectSampleSize   = 64 * 1024
	fallbackChunkBytes = 15 * 1024
	// MaxChapterBytes caps any single indexed TXT chapter so mobile fetching and CSS pagination stay instant.
	MaxChapterBytes  = 64 * 1024
	splitTargetBytes = 48 * 1024
	maxHeadingRunes  = 64
)

// IndexChapters streams a TXT file, detects encoding (unless overridden),
// extracts title/author heuristics, and builds exact byte-offset chapter slices.
func IndexChapters(filePath string, encodingOverride string, customRegex string) (*IndexedTXT, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := st.Size()

	sampleBuf := make([]byte, detectSampleSize)
	n, err := f.Read(sampleBuf)
	if err != nil && err != io.EOF {
		return nil, err
	}
	sample := sampleBuf[:n]

	enc, bomLen := DetectEncoding(sample)
	if norm := NormalizeEncoding(encodingOverride); norm != "" {
		enc = norm
		// Only keep BOM skip when override matches detected BOM encoding.
		if enc == EncUTF8 && !bytes.HasPrefix(sample, []byte{0xEF, 0xBB, 0xBF}) {
			bomLen = 0
		} else if enc == EncUTF16LE && !bytes.HasPrefix(sample, []byte{0xFF, 0xFE}) {
			bomLen = 0
		} else if enc == EncUTF16BE && !bytes.HasPrefix(sample, []byte{0xFE, 0xFF}) {
			bomLen = 0
		} else if enc == EncGB18030 || enc == EncBig5 {
			bomLen = 0
		}
	}

	var customRe *regexp.Regexp
	if strings.TrimSpace(customRegex) != "" {
		customRe, err = regexp.Compile(customRegex)
		if err != nil {
			return nil, fmt.Errorf("invalid custom chapter regex: %w", err)
		}
	}

	if _, err := f.Seek(int64(bomLen), io.SeekStart); err != nil {
		return nil, err
	}

	res := &IndexedTXT{
		Encoding: enc,
	}
	res.Title, res.Author = guessMetaFromFilename(filePath)

	type heading struct {
		title  string
		offset int64
		depth  int
	}
	var headings []heading
	var nonEmptySeen int
	var firstRunes int
	var introBuf strings.Builder
	collectingIntro := false

	offset := int64(bomLen)
	reader := bufio.NewReaderSize(f, 64*1024)

	for {
		lineBytes, lineErr := readRawLine(reader, enc)
		if len(lineBytes) == 0 && lineErr == io.EOF {
			break
		}
		if lineErr != nil && lineErr != io.EOF {
			return nil, lineErr
		}
		lineStart := offset
		offset += int64(len(lineBytes))

		decoded, _ := Decode(lineBytes, enc)
		trimmed := strings.TrimSpace(strings.TrimLeft(decoded, "\u3000\ufeff"))
		if trimmed != "" {
			nonEmptySeen++
			if nonEmptySeen <= 60 {
				if res.Author == "" {
					if m := authorLineRe.FindStringSubmatch(trimmed); len(m) == 2 {
						a := strings.TrimSpace(m[1])
						if utf8.RuneCountInString(a) > 0 && utf8.RuneCountInString(a) <= 40 {
							res.Author = a
						}
					}
				}
				if m := introLineRe.FindStringSubmatch(trimmed); len(m) == 2 {
					collectingIntro = true
					if s := strings.TrimSpace(m[1]); s != "" {
						introBuf.WriteString(s)
					}
				} else if collectingIntro && introBuf.Len() < 600 {
					if isHeading(trimmed, customRe) {
						collectingIntro = false
					} else {
						if introBuf.Len() > 0 {
							introBuf.WriteString("\n")
						}
						introBuf.WriteString(trimmed)
					}
				}
			}

			if isHeading(trimmed, customRe) {
				depth := 0
				if strings.HasPrefix(trimmed, "第") && strings.ContainsRune(trimmed, '卷') && !strings.ContainsRune(trimmed, '章') {
					depth = 0
				} else if strings.HasPrefix(trimmed, "卷") {
					depth = 0
				} else if len(headings) > 0 && headings[0].depth == 0 && strings.ContainsRune(headings[0].title, '卷') {
					depth = 1
				}
				headings = append(headings, heading{
					title:  truncateRunes(trimmed, maxHeadingRunes),
					offset: lineStart,
					depth:  depth,
				})
				collectingIntro = false
			} else if len(headings) == 0 {
				firstRunes += utf8.RuneCountInString(trimmed)
			}
		}

		if lineErr == io.EOF {
			break
		}
	}

	if res.Intro == "" && introBuf.Len() > 0 {
		res.Intro = truncateRunes(strings.TrimSpace(introBuf.String()), 500)
	}

	if len(headings) > 0 {
		if headings[0].offset > int64(bomLen) && firstRunes > 20 {
			res.Chapters = append(res.Chapters, ChapterMeta{
				Title:       "序 / 引言",
				Depth:       0,
				StartOffset: int64(bomLen),
				EndOffset:   headings[0].offset,
			})
		}
		for i, h := range headings {
			end := fileSize
			if i+1 < len(headings) {
				end = headings[i+1].offset
			}
			res.Chapters = append(res.Chapters, ChapterMeta{
				Title:       h.title,
				Depth:       h.depth,
				StartOffset: h.offset,
				EndOffset:   end,
			})
		}
	} else {
		// Fallback: split cleanly on line boundaries into ~15KB segments.
		chunks, err := buildFallbackChunks(f, int64(bomLen), fileSize, enc)
		if err != nil {
			return nil, err
		}
		res.Chapters = chunks
	}

	if len(res.Chapters) == 0 {
		res.Chapters = []ChapterMeta{{
			Title:       "全文",
			StartOffset: int64(bomLen),
			EndOffset:   fileSize,
		}}
	}

	split, err := splitOversizedChapters(f, res.Chapters, enc, MaxChapterBytes, splitTargetBytes)
	if err != nil {
		return nil, err
	}
	res.Chapters = split

	return res, nil
}

// splitOversizedChapters breaks any chapter larger than maxBytes on clean line boundaries
// so giant anthology/unstructured chapters stay fast to transfer and paginate on mobile.
func splitOversizedChapters(f *os.File, chapters []ChapterMeta, enc string, maxBytes, targetBytes int64) ([]ChapterMeta, error) {
	if maxBytes <= 0 || targetBytes <= 0 {
		return chapters, nil
	}
	out := make([]ChapterMeta, 0, len(chapters))
	for _, ch := range chapters {
		size := ch.EndOffset - ch.StartOffset
		if size <= maxBytes {
			out = append(out, ch)
			continue
		}
		if _, err := f.Seek(ch.StartOffset, io.SeekStart); err != nil {
			return nil, err
		}
		r := bufio.NewReaderSize(io.LimitReader(f, size), 64*1024)
		type span struct{ start, end int64 }
		var parts []span
		partStart := ch.StartOffset
		pos := ch.StartOffset

		for pos < ch.EndOffset {
			lineBytes, err := readRawLine(r, enc)
			if len(lineBytes) == 0 && err == io.EOF {
				break
			}
			if err != nil && err != io.EOF {
				return nil, err
			}
			pos += int64(len(lineBytes))
			if pos > ch.EndOffset {
				pos = ch.EndOffset
			}
			// Avoid leaving a tiny trailing tail (< 8KB) as its own stub chapter.
			if pos-partStart >= targetBytes && ch.EndOffset-pos >= 8*1024 {
				parts = append(parts, span{start: partStart, end: pos})
				partStart = pos
			}
			if err == io.EOF {
				break
			}
		}
		if pos > partStart {
			parts = append(parts, span{start: partStart, end: pos})
		}
		if len(parts) <= 1 {
			out = append(out, ch)
			continue
		}
		total := len(parts)
		for i, sp := range parts {
			out = append(out, ChapterMeta{
				Title:       fmt.Sprintf("%s（%d/%d）", ch.Title, i+1, total),
				Depth:       ch.Depth,
				StartOffset: sp.start,
				EndOffset:   sp.end,
			})
		}
	}
	return out, nil
}

func buildFallbackChunks(f *os.File, start, fileSize int64, enc string) ([]ChapterMeta, error) {
	if fileSize <= start {
		return nil, nil
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(f, 64*1024)
	var chunks []ChapterMeta
	chunkStart := start
	pos := start
	idx := 1

	for {
		lineBytes, err := readRawLine(r, enc)
		if len(lineBytes) == 0 && err == io.EOF {
			break
		}
		if err != nil && err != io.EOF {
			return nil, err
		}
		pos += int64(len(lineBytes))
		if pos-chunkStart >= fallbackChunkBytes {
			chunks = append(chunks, ChapterMeta{
				Title:       fmt.Sprintf("第 %d 节", idx),
				StartOffset: chunkStart,
				EndOffset:   pos,
			})
			idx++
			chunkStart = pos
		}
		if err == io.EOF {
			break
		}
	}
	if pos > chunkStart {
		chunks = append(chunks, ChapterMeta{
			Title:       fmt.Sprintf("第 %d 节", idx),
			StartOffset: chunkStart,
			EndOffset:   pos,
		})
	}
	return chunks, nil
}

// readRawLine reads up to and including the next newline in the raw byte encoding.
func readRawLine(r *bufio.Reader, enc string) ([]byte, error) {
	if enc != EncUTF16LE && enc != EncUTF16BE {
		return r.ReadBytes('\n')
	}
	// 2-byte aligned line feed detection for UTF-16.
	var buf []byte
	var pair [2]byte
	for {
		b0, err := r.ReadByte()
		if err != nil {
			if err == io.EOF && len(buf) > 0 {
				return buf, io.EOF
			}
			return buf, err
		}
		pair[0] = b0
		b1, err := r.ReadByte()
		if err != nil {
			buf = append(buf, b0)
			return buf, err
		}
		pair[1] = b1
		buf = append(buf, b0, b1)
		if enc == EncUTF16LE && pair[0] == 0x0A && pair[1] == 0x00 {
			return buf, nil
		}
		if enc == EncUTF16BE && pair[0] == 0x00 && pair[1] == 0x0A {
			return buf, nil
		}
		if len(buf) > 2<<20 {
			return buf, nil
		}
	}
}

func isHeading(line string, customRe *regexp.Regexp) bool {
	rc := utf8.RuneCountInString(line)
	if rc == 0 || rc > maxHeadingRunes {
		return false
	}
	if customRe != nil {
		return customRe.MatchString(line)
	}
	// Filter out long dialogue or narrative sentences mistakenly matching chapter starts.
	if rc > 28 && (strings.HasSuffix(line, "。") || strings.HasSuffix(line, "”") || strings.HasSuffix(line, "？") || strings.HasSuffix(line, "！")) {
		return false
	}
	if strings.HasPrefix(line, "“") || strings.HasPrefix(line, "\"") || strings.HasPrefix(line, "「") {
		return false
	}
	for _, re := range defaultChapterPatterns {
		if re.MatchString(line) {
			return true
		}
	}
	return false
}

func guessMetaFromFilename(filePath string) (title, author string) {
	base := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	base = strings.TrimSpace(base)
	if m := filenameBookRe.FindStringSubmatch(base); len(m) == 2 {
		title = strings.TrimSpace(m[1])
		rest := strings.TrimSpace(strings.Replace(base, m[0], "", 1))
		rest = strings.Trim(rest, " -_·—")
		if rest != "" {
			if am := filenameAuthRe.FindStringSubmatch(rest); len(am) == 2 {
				author = strings.TrimSpace(am[1])
			} else {
				author = rest
			}
		}
		return title, author
	}
	if idx := strings.Index(base, " - "); idx > 0 {
		return strings.TrimSpace(base[:idx]), strings.TrimSpace(base[idx+3:])
	}
	if idx := strings.Index(base, " 作者："); idx > 0 {
		return strings.TrimSpace(base[:idx]), strings.TrimSpace(base[idx+len(" 作者："):])
	}
	return base, ""
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// ReadChapter reads and decodes a single chapter slice as clean paragraphs.
func ReadChapter(filePath, enc string, startOffset, endOffset int64) ([]string, error) {
	if endOffset < startOffset {
		return nil, fmt.Errorf("invalid chapter offsets %d..%d", startOffset, endOffset)
	}
	size := endOffset - startOffset
	if size == 0 {
		return []string{}, nil
	}
	// Safety cap for single chapter slice (20MB).
	if size > 20<<20 {
		size = 20 << 20
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, size))
	if err != nil {
		return nil, err
	}
	text, err := Decode(raw, enc)
	if err != nil && text == "" {
		return nil, err
	}
	return splitParagraphs(text), nil
}

func splitParagraphs(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(strings.TrimLeft(ln, "\u3000\ufeff"))
		if ln == "" {
			continue
		}
		out = append(out, ln)
	}
	return out
}

// SearchInFile streams indexed chapters looking for query matches (case-insensitive).
func SearchInFile(filePath, enc string, chapters []ChapterMeta, query string, maxResults int) ([]SearchHit, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return []SearchHit{}, nil
	}
	if maxResults <= 0 {
		maxResults = 50
	}
	hits := make([]SearchHit, 0)
	for i, ch := range chapters {
		if strings.Contains(strings.ToLower(ch.Title), q) {
			hits = append(hits, SearchHit{
				ChapterIndex:   i,
				ChapterTitle:   ch.Title,
				ParagraphIndex: 0,
				Snippet:        ch.Title,
			})
			if len(hits) >= maxResults {
				return hits, nil
			}
		}
		paras, err := ReadChapter(filePath, enc, ch.StartOffset, ch.EndOffset)
		if err != nil {
			continue
		}
		for pi, p := range paras {
			lp := strings.ToLower(p)
			if pos := strings.Index(lp, q); pos >= 0 {
				hits = append(hits, SearchHit{
					ChapterIndex:   i,
					ChapterTitle:   ch.Title,
					ParagraphIndex: pi,
					Snippet:        makeSnippet(p, pos, len(q)),
				})
				if len(hits) >= maxResults {
					return hits, nil
				}
			}
		}
	}
	return hits, nil
}

func makeSnippet(s string, matchBytePos, matchByteLen int) string {
	const radius = 36
	rs := []rune(s)
	// Convert byte offset to rune offset cleanly.
	runeStart := utf8.RuneCountInString(s[:min(matchBytePos, len(s))])
	runeEnd := runeStart + utf8.RuneCountInString(s[min(matchBytePos, len(s)):min(matchBytePos+matchByteLen, len(s))])
	from := max(0, runeStart-radius)
	to := min(len(rs), runeEnd+radius)
	prefix := ""
	suffix := ""
	if from > 0 {
		prefix = "…"
	}
	if to < len(rs) {
		suffix = "…"
	}
	return prefix + string(rs[from:to]) + suffix
}
