package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

type urlOptions struct {
	Method  string            `json:"method"`
	Body    any               `json:"body"`
	Headers map[string]string `json:"headers"`
	Charset string            `json:"charset"`
}

// RequestSpec represents a built HTTP request from a Legado URL template.
type RequestSpec struct {
	Method  string
	URL     string
	Body    string
	Headers map[string]string
	Charset string
}

// parseFlexibleJSONObject parses either standard JSON objects or Legado JS-style
// single-quoted option literals (e.g. {'charset':'gbk','method':'POST','body':'...'}).
func parseFlexibleJSONObject(raw string) ([]byte, error) {
	trim := strings.TrimSpace(raw)
	if trim == "" {
		return nil, fmt.Errorf("empty object")
	}
	if json.Valid([]byte(trim)) {
		return []byte(trim), nil
	}
	// Fallback: evaluate pure object literal in an isolated, empty goja VM with strict timeout.
	vm := goja.New()
	timer := time.AfterFunc(200*time.Millisecond, func() {
		vm.Interrupt("timeout")
	})
	defer timer.Stop()
	v, err := vm.RunString("JSON.stringify((" + trim + "))")
	if err != nil {
		return nil, fmt.Errorf("parse url options: %w", err)
	}
	out := v.String()
	if !json.Valid([]byte(out)) {
		return nil, fmt.Errorf("invalid options json")
	}
	return []byte(out), nil
}

// splitURLAndOptions splits `url,{json_options}` carefully while respecting strings.
func splitURLAndOptions(tpl string) (string, string) {
	inSingle := false
	inDouble := false
	for i := 0; i < len(tpl)-1; i++ {
		c := tpl[i]
		if c == '\\' && (inSingle || inDouble) {
			i++
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble && c == ',' {
			rest := strings.TrimSpace(tpl[i+1:])
			if strings.HasPrefix(rest, "{") {
				return strings.TrimSpace(tpl[:i]), rest
			}
		}
	}
	return strings.TrimSpace(tpl), ""
}

// BuildRequest parses a Legado search/explore URL template (`url` or `url,{json_options}`).
func BuildRequest(baseURL, tpl, keyword string, page int, sourceHeader string) (*RequestSpec, error) {
	tpl = strings.TrimSpace(tpl)
	if tpl == "" {
		return nil, fmt.Errorf("empty url template")
	}
	if page <= 0 {
		page = 1
	}

	rawURL, optStr := splitURLAndOptions(tpl)
	var opts urlOptions
	if optStr != "" {
		// Pre-substitute {{key}} / {{page}} in JSON object bodies only after we inspect charset,
		// or replace safely before parsing when option uses quoted/unquoted {{key}} inside JSON.
		normalized, err := parseFlexibleJSONObject(optStr)
		if err != nil {
			safeOpt := strings.ReplaceAll(optStr, `"{{key}}"`, `"__KEY__"`)
			safeOpt = strings.ReplaceAll(safeOpt, `'{{key}}'`, `'__KEY__'`)
			safeOpt = strings.ReplaceAll(safeOpt, "{{key}}", `"__KEY__"`)
			safeOpt = strings.ReplaceAll(safeOpt, `"{{page}}"`, `"__PAGE__"`)
			safeOpt = strings.ReplaceAll(safeOpt, `'{{page}}'`, `'__PAGE__'`)
			safeOpt = strings.ReplaceAll(safeOpt, "{{page}}", `"__PAGE__"`)
			normalized, err = parseFlexibleJSONObject(safeOpt)
			if err != nil {
				return nil, fmt.Errorf("parse url options: %w", err)
			}
		}
		if err := json.Unmarshal(normalized, &opts); err != nil {
			return nil, fmt.Errorf("unmarshal url options: %w", err)
		}
	}

	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodPost {
		return nil, fmt.Errorf("unsupported method %q", method)
	}

	charset := strings.TrimSpace(opts.Charset)
	encKey := encodeKeyword(keyword, charset)
	pageStr := strconv.Itoa(page)

	finalURL := strings.ReplaceAll(rawURL, "{{key}}", encKey)
	finalURL = strings.ReplaceAll(finalURL, "{{encodeURI(key)}}", url.QueryEscape(keyword))
	finalURL = strings.ReplaceAll(finalURL, "{{encodeURIComponent(key)}}", url.QueryEscape(keyword))
	finalURL = strings.ReplaceAll(finalURL, "{{page}}", pageStr)
	finalURL = strings.ReplaceAll(finalURL, "{{baseUrl}}", baseURL)
	finalURL = strings.ReplaceAll(finalURL, "{{source.bookSourceUrl}}", baseURL)
	finalURL = ResolveURL(baseURL, finalURL)

	var body string
	isJSONBody := false
	switch b := opts.Body.(type) {
	case string:
		body = b
		body = strings.ReplaceAll(body, "{{key}}", encKey)
		body = strings.ReplaceAll(body, "{{page}}", pageStr)
		body = strings.ReplaceAll(body, "__KEY__", encKey)
		body = strings.ReplaceAll(body, "__PAGE__", pageStr)
		trimB := strings.TrimSpace(body)
		if strings.HasPrefix(trimB, "{") || strings.HasPrefix(trimB, "[") {
			isJSONBody = true
		}
	case map[string]any, []any:
		raw, _ := json.Marshal(b)
		body = string(raw)
		body = strings.ReplaceAll(body, "{{key}}", jsonEscapeString(keyword))
		body = strings.ReplaceAll(body, "__KEY__", jsonEscapeString(keyword))
		body = strings.ReplaceAll(body, "{{page}}", pageStr)
		body = strings.ReplaceAll(body, "__PAGE__", pageStr)
		isJSONBody = true
	case nil:
	default:
		body = fmt.Sprint(b)
	}

	headers := map[string]string{}
	if strings.TrimSpace(sourceHeader) != "" {
		if normHdr, err := parseFlexibleJSONObject(sourceHeader); err == nil {
			var hdrMap map[string]any
			if err := json.Unmarshal(normHdr, &hdrMap); err == nil {
				for k, v := range hdrMap {
					headers[k] = fmt.Sprint(v)
				}
			}
		}
	}
	for k, v := range opts.Headers {
		headers[k] = v
	}
	if method == http.MethodPost && headers["Content-Type"] == "" && headers["content-type"] == "" {
		if isJSONBody {
			headers["Content-Type"] = "application/json; charset=UTF-8"
		} else {
			headers["Content-Type"] = "application/x-www-form-urlencoded"
		}
	}

	return &RequestSpec{
		Method:  method,
		URL:     finalURL,
		Body:    body,
		Headers: headers,
		Charset: charset,
	}, nil
}

func jsonEscapeString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	out := strings.TrimSpace(buf.String())
	if len(out) >= 2 && out[0] == '"' && out[len(out)-1] == '"' {
		return out[1 : len(out)-1]
	}
	return out
}

func encodeKeyword(keyword, charset string) string {
	switch strings.ToUpper(strings.TrimSpace(charset)) {
	case "GBK", "GB2312", "GB18030", "CP936":
		enc, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(keyword))
		if err == nil {
			return percentEncodeBytes(enc)
		}
	case "BIG5", "BIG-5":
		enc, _, err := transform.Bytes(traditionalchinese.Big5.NewEncoder(), []byte(keyword))
		if err == nil {
			return percentEncodeBytes(enc)
		}
	}
	return url.QueryEscape(keyword)
}

func percentEncodeBytes(b []byte) string {
	const hexChars = "0123456789ABCDEF"
	var out strings.Builder
	for _, c := range b {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			out.WriteByte(c)
		} else if c == ' ' {
			out.WriteByte('+')
		} else {
			out.WriteByte('%')
			out.WriteByte(hexChars[c>>4])
			out.WriteByte(hexChars[c&0x0F])
		}
	}
	return out.String()
}
