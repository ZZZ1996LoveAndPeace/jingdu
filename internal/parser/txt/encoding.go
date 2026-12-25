package txt

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

const (
	EncUTF8    = "UTF-8"
	EncUTF16LE = "UTF-16LE"
	EncUTF16BE = "UTF-16BE"
	EncGB18030 = "GB18030"
	EncBig5    = "Big5"
)

// NormalizeEncoding maps user-supplied aliases to canonical encoding names.
func NormalizeEncoding(name string) string {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "", "AUTO":
		return ""
	case "UTF-8", "UTF8":
		return EncUTF8
	case "GBK", "GB2312", "GB18030", "CP936":
		return EncGB18030
	case "BIG5", "BIG-5", "CP950":
		return EncBig5
	case "UTF-16", "UTF-16LE", "UTF16LE":
		return EncUTF16LE
	case "UTF-16BE", "UTF16BE":
		return EncUTF16BE
	default:
		return EncUTF8
	}
}

// DetectEncoding detects text encoding from a sample (up to ~64KB) and returns
// the canonical encoding name along with any BOM byte length to skip at file start.
func DetectEncoding(sample []byte) (string, int) {
	if len(sample) == 0 {
		return EncUTF8, 0
	}
	if len(sample) >= 3 && sample[0] == 0xEF && sample[1] == 0xBB && sample[2] == 0xBF {
		return EncUTF8, 3
	}
	if len(sample) >= 2 && sample[0] == 0xFF && sample[1] == 0xFE {
		return EncUTF16LE, 2
	}
	if len(sample) >= 2 && sample[0] == 0xFE && sample[1] == 0xFF {
		return EncUTF16BE, 2
	}

	// Trim up to 3 trailing bytes in case sample cut mid-rune.
	trimmed := sample
	if len(sample) > 16 {
		for i := 0; i < 4 && len(trimmed) > 0; i++ {
			if utf8.Valid(trimmed) {
				break
			}
			trimmed = trimmed[:len(trimmed)-1]
		}
	}
	if utf8.Valid(trimmed) {
		return EncUTF8, 0
	}

	// Heuristic UTF-16 without BOM (lots of alternating NUL bytes).
	if len(sample) >= 16 {
		var evenZero, oddZero int
		pairs := len(sample) / 2
		for i := 0; i < pairs*2; i += 2 {
			if sample[i] == 0 {
				evenZero++
			}
			if sample[i+1] == 0 {
				oddZero++
			}
		}
		if oddZero > pairs/4 && evenZero < pairs/16 {
			return EncUTF16LE, 0
		}
		if evenZero > pairs/4 && oddZero < pairs/16 {
			return EncUTF16BE, 0
		}
	}

	gbScore := scoreDecoded(sample, simplifiedchinese.GB18030, "的了是在不有这人我他中大来上个到说们为子和你地出")
	b5Score := scoreDecoded(sample, traditionalchinese.Big5, "的了是在不有這人我他中大來上個到說們為子和你地出國會發書體點")
	if b5Score > gbScore+15 {
		return EncBig5, 0
	}
	return EncGB18030, 0
}

func scoreDecoded(sample []byte, enc encoding.Encoding, freqChars string) int {
	// Trim sample safely if very large.
	if len(sample) > 32768 {
		sample = sample[:32768]
	}
	decoded, _, err := transform.Bytes(enc.NewDecoder(), sample)
	if err != nil && len(decoded) == 0 {
		return -100000
	}
	s := string(decoded)
	score := 0
	for _, r := range s {
		switch {
		case r == utf8.RuneError:
			score -= 50
		case r >= 0x4E00 && r <= 0x9FFF:
			score += 2
			if strings.ContainsRune(freqChars, r) {
				score += 5
			}
		case r == '，' || r == '。' || r == '！' || r == '？' || r == '“' || r == '”' || r == '：' || r == '、' || r == '「' || r == '」':
			score += 4
		case (r >= 0x20 && r <= 0x7E) || r == '\n' || r == '\r' || r == '\t' || r == '　':
			score += 1
		case r < 0x20:
			score -= 10
		}
	}
	return score
}

// Decode converts raw bytes from encoding name into UTF-8 string.
func Decode(raw []byte, encName string) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	norm := NormalizeEncoding(encName)
	switch norm {
	case "", EncUTF8:
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		return string(bytes.ToValidUTF8(raw, []byte("\uFFFD"))), nil
	case EncUTF16LE:
		raw = bytes.TrimPrefix(raw, []byte{0xFF, 0xFE})
		dec := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder()
		out, _, err := transform.Bytes(dec, raw)
		return string(out), err
	case EncUTF16BE:
		raw = bytes.TrimPrefix(raw, []byte{0xFE, 0xFF})
		dec := unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewDecoder()
		out, _, err := transform.Bytes(dec, raw)
		return string(out), err
	case EncGB18030:
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), raw)
		return string(out), err
	case EncBig5:
		out, _, err := transform.Bytes(traditionalchinese.Big5.NewDecoder(), raw)
		return string(out), err
	default:
		return string(bytes.ToValidUTF8(raw, []byte("\uFFFD"))), nil
	}
}
