package servetest

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Sections of a package's error golden, in file order.
const (
	// ErrorSectionCodes holds every cerrors code through each writer that
	// takes an error.
	ErrorSectionCodes = "codes"
	// ErrorSectionReasons holds every reason, exception, sentinel or message
	// keyword a writer tells apart, through that writer.
	ErrorSectionReasons = "reasons"
	// ErrorSectionPairs holds every explicit (status, code) pair a handler
	// site passes to a writer, and every writer with a fixed answer.
	ErrorSectionPairs = "pairs"
)

// reqIDPlaceholder replaces a request id in a header or JSON field.
const reqIDPlaceholder = "{reqid}"

// ErrorGoldenMessage is the message every error golden case carries. The
// quotes, ampersand and angle brackets pin how each writer escapes them.
const ErrorGoldenMessage = `golden "msg" & <tag>`

const (
	errorGoldenFileMode os.FileMode = 0o600
	errorGoldenDirMode  os.FileMode = 0o750
)

// ErrorCase is one answer of a package's error golden. Write calls one of the
// package's error writers; the golden records what it wrote.
type ErrorCase struct {
	Section string
	Name    string
	Write   func(w http.ResponseWriter, r *http.Request)
}

// comparedErrorHeaders are the headers an X-row golden records: the ones a
// client reads to parse an error.
func comparedErrorHeaders() []string {
	return []string{"Content-Type", "X-Amzn-Errortype", "X-Amzn-Query-Error", "X-Ms-Error-Code", "Www-Authenticate", "Retry-After"}
}

// requestIDHeaders carry a request id; their values become {reqid}.
func requestIDHeaders() map[string]bool {
	return map[string]bool{
		"X-Amzn-Requestid":            true,
		"X-Amz-Request-Id":            true,
		"X-Amz-Id-2":                  true,
		"X-Ms-Request-Id":             true,
		"X-Ms-Correlation-Request-Id": true,
		"Opc-Request-Id":              true,
	}
}

// requestIDKeys are the JSON fields that carry a request id, lower case.
func requestIDKeys() map[string]bool {
	return map[string]bool{"requestid": true, "request_id": true, "opc-request-id": true}
}

// errorNormaliser replaces what changes from run to run in an error answer:
// the listener address, request ids, UUIDs, times and multipart boundaries.
type errorNormaliser struct {
	host, uuid, rfc3339, rfc1123, xmlReqID, boundary *regexp.Regexp
}

func newErrorNormaliser() errorNormaliser {
	return errorNormaliser{
		host:    regexp.MustCompile(`(127\.0\.0\.1|localhost):\d+`),
		uuid:    regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`),
		rfc3339: regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`),
		rfc1123: regexp.MustCompile(`(Mon|Tue|Wed|Thu|Fri|Sat|Sun), \d{2} (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) ` +
			`\d{4} \d{2}:\d{2}:\d{2} (GMT|UTC|[+-]\d{4})`),
		xmlReqID: regexp.MustCompile(`<(RequestId|RequestID|requestId)>[^<]*</(RequestId|RequestID|requestId)>`),
		boundary: regexp.MustCompile(`boundary="?([^";\s]+)`),
	}
}

// NormaliseErrorText replaces the listener address with {host}, request ids
// in XML with {reqid}, UUIDs with {uuid} and times with {time}.
func NormaliseErrorText(s string) string { return newErrorNormaliser().text(s) }

func (n errorNormaliser) text(s string) string {
	s = n.xmlReqID.ReplaceAllString(s, "<$1>{reqid}</$2>")
	s = n.uuid.ReplaceAllString(s, "{uuid}")
	s = n.rfc3339.ReplaceAllString(s, "{time}")
	s = n.rfc1123.ReplaceAllString(s, "{time}")

	return n.host.ReplaceAllString(s, "{host}")
}

func (n errorNormaliser) header(name, value string) string {
	if requestIDHeaders()[http.CanonicalHeaderKey(name)] {
		return reqIDPlaceholder
	}

	return n.text(value)
}

// boundaries names each multipart boundary in the Content-Type and the body
// {boundary1}, {boundary2}, ... in the order they first appear, since
// mime/multipart picks them at random.
func (n errorNormaliser) boundaries(header http.Header, body []byte) (outHeader http.Header, outBody []byte) {
	var pairs []string

	seen := map[string]bool{}

	for _, m := range n.boundary.FindAllStringSubmatch(header.Get("Content-Type")+"\n"+string(body), -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			pairs = append(pairs, m[1], fmt.Sprintf("{boundary%d}", len(seen)))
		}
	}

	if len(pairs) == 0 {
		return header, body
	}

	r := strings.NewReplacer(pairs...)
	out := make(http.Header, len(header))

	for k, vs := range header {
		for _, v := range vs {
			out[k] = append(out[k], r.Replace(v))
		}
	}

	return out, []byte(r.Replace(string(body)))
}

// body renders a JSON body as sorted, indented JSON, a CBOR body as the same
// JSON of its decoded value, and any other body as text, all normalised.
// escapeHTML keeps json.Marshal's \u0026-style escapes of &, < and >.
func (n errorNormaliser) body(contentType string, body []byte, escapeHTML bool) (string, error) {
	var v any

	switch {
	case strings.Contains(contentType, "cbor") && len(body) > 0:
		d, err := decodeCBOR(body)
		if err != nil {
			return "", fmt.Errorf("decode CBOR body: %w: %s", err, hex.EncodeToString(body))
		}

		v = d
	case len(bytes.TrimSpace(body)) == 0:
		return "", nil
	case strings.Contains(contentType, "json"):
		if err := json.Unmarshal(body, &v); err != nil {
			return "", fmt.Errorf("decode JSON body: %w: %s", err, body)
		}
	default:
		return n.text(strings.TrimSpace(string(body))), nil
	}

	var out bytes.Buffer

	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(escapeHTML)
	enc.SetIndent("", "  ")

	if err := enc.Encode(n.json(v)); err != nil {
		return "", err
	}

	return strings.TrimSuffix(out.String(), "\n"), nil
}

func (n errorNormaliser) json(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if requestIDKeys()[strings.ToLower(k)] {
				x[k] = reqIDPlaceholder
				continue
			}

			x[k] = n.json(e)
		}

		return x
	case []any:
		for i, e := range x {
			x[i] = n.json(e)
		}

		return x
	case string:
		return n.text(x)
	}

	return v
}

// RenderError renders an error answer the way the X-row goldens record it:
// the status, the compared headers, a blank line, then the body, all
// normalised.
func RenderError(status int, header http.Header, body []byte) (string, error) {
	n := newErrorNormaliser()
	header, body = n.boundaries(header.Clone(), body)

	// How long to wait is the server's choice; that it says so is documented.
	if header.Get("Retry-After") != "" {
		header.Set("Retry-After", "{seconds}")
	}

	text, err := n.body(header.Get("Content-Type"), body, true)
	if err != nil {
		return "", err
	}

	return n.render(status, header, comparedErrorHeaders(), text), nil
}

func (n errorNormaliser) render(status int, header http.Header, names []string, body string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "status: %d\n", status)

	for _, h := range names {
		if v := header.Get(h); v != "" {
			fmt.Fprintf(&b, "%s: %s\n", h, n.header(h, v))
		}
	}

	b.WriteString("\n")
	b.WriteString(body)
	b.WriteString("\n")

	return b.String()
}

// renderWrittenError renders what a writer wrote for an error golden: unlike
// an X row it keeps every header the writer set, leaves &, < and > in JSON
// unescaped, and keeps a JSON or CBOR body that does not decode under a
// marker line.
func renderWrittenError(rec *httptest.ResponseRecorder) string {
	n := newErrorNormaliser()
	header, body := n.boundaries(rec.Header(), rec.Body.Bytes())

	names := make([]string, 0, len(header))
	for h := range header {
		names = append(names, h)
	}

	sort.Strings(names)

	contentType := header.Get("Content-Type")

	text, err := n.body(contentType, body, false)

	switch {
	case err != nil && strings.Contains(contentType, "cbor"):
		text = "invalid CBOR body:\n" + hex.EncodeToString(body)
	case err != nil:
		text = "invalid JSON body:\n" + n.text(strings.TrimSpace(string(body)))
	}

	return n.render(rec.Code, header, names, text)
}

// CheckErrorsGolden renders every case and compares the result with the
// golden file at path. With update it rewrites the file instead.
func CheckErrorsGolden(tb testing.TB, path string, update bool, cases []ErrorCase) {
	tb.Helper()

	got := RenderErrorCases(cases)

	if update {
		if err := os.MkdirAll(filepath.Dir(path), errorGoldenDirMode); err != nil {
			tb.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(got), errorGoldenFileMode); err != nil {
			tb.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		tb.Fatal(err)
	}

	if string(want) != got {
		tb.Errorf("%s differs from what today's writers answer; rerun with -update only for the codes the commit names:\n%s",
			path, lineDiff(string(want), got))
	}
}

// RenderErrorCases renders the cases section by section: a [section] line,
// then per case a "## name" line and the answer. A section with no case is
// left out. A writer that panics renders as its panic value.
func RenderErrorCases(cases []ErrorCase) string {
	var b strings.Builder

	for _, section := range []string{ErrorSectionCodes, ErrorSectionReasons, ErrorSectionPairs} {
		header := false

		for _, c := range cases {
			if c.Section != section {
				continue
			}

			if !header {
				fmt.Fprintf(&b, "[%s]\n", section)

				header = true
			}

			fmt.Fprintf(&b, "## %s\n%s\n", c.Name, renderErrorCase(c))
		}
	}

	return b.String()
}

func renderErrorCase(c ErrorCase) (out string) {
	defer func() {
		if v := recover(); v != nil {
			out = fmt.Sprintf("panic: %v\n", v)
		}
	}()

	rec := httptest.NewRecorder()
	c.Write(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody))

	return renderWrittenError(rec)
}

// lineDiff lists the lines of want and got that differ, by line number.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")

	var b strings.Builder

	for i := range max(len(w), len(g)) {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}

		if i < len(g) {
			gl = g[i]
		}

		if wl != gl {
			fmt.Fprintf(&b, "line %d:\n- %s\n+ %s\n", i+1, wl, gl)
		}
	}

	return b.String()
}
