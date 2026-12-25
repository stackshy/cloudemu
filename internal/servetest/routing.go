package servetest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// RoutingRow is one probe of a routing golden file: a request and the route
// that answers it today. Each cloud's server package keeps one file,
// testdata/routing_golden.txt, so a change to any routing rule shows up as a
// diff of that file.
//
// The file format, one row per line:
//
//	# comment
//	[section]
//	<method> <host> <target> [<Header>:<value>]... [sigv4=<service>] [body=<body>] -> <winner> [expected-after <route>]
//
// host "-" keeps the request's default host. target is the path with an
// optional query. sigv4=<service> adds a SigV4 Authorization header whose
// credential scope names service in us-east-1, and its X-Amz-Date (auth is
// off in the goldens, so the signature is not checked; the scope is what
// routing reads). Text between backquotes keeps its spaces and loses the
// quotes, so a header value or a body may hold spaces. A section names the
// server or scenario the rows below it run against; the meaning is the
// test's.
//
// expected-after names the route that will answer the row once the router
// declares it; such a row's winner is pinned by hand and -update leaves it.
type RoutingRow struct {
	Line          int
	Section       string
	Method        string
	Host          string
	Target        string
	Header        http.Header
	Body          string
	Winner        string
	ExpectedAfter string
}

// ErrBadRoutingRow means a routing golden line breaks the format.
var ErrBadRoutingRow = errors.New("servetest: bad routing golden row")

const (
	routingArrow         = "->"
	routingExpectedAfter = "expected-after"
	routingNoHost        = "-"
	routingRequestFields = 3 // method, host, target

	routingFileMode os.FileMode = 0o600
)

// Name identifies the row in test output.
func (r *RoutingRow) Name() string {
	host := r.Host
	if host == routingNoHost {
		host = ""
	}

	name := fmt.Sprintf("line %d: %s %s%s", r.Line, r.Method, host, r.Target)
	if r.Section != "" {
		name = "[" + r.Section + "] " + name
	}

	return name
}

// Request builds the row's request for an in-process handler.
func (r *RoutingRow) Request() *http.Request {
	var body io.Reader = http.NoBody
	if r.Body != "" {
		body = strings.NewReader(r.Body)
	}

	req := httptest.NewRequestWithContext(context.Background(), r.Method, r.Target, body)

	if r.Host != routingNoHost {
		req.Host = r.Host
	}

	for k, vs := range r.Header {
		req.Header[k] = append([]string(nil), vs...)
	}

	return req
}

// sigV4Date is the X-Amz-Date of a sigv4= row, the day its credential scope
// names.
const sigV4Date = "20260101T000000Z"

// SigV4Authorization is an Authorization header with a SigV4 credential scope
// for service in us-east-1, as a signed request carries it. The signature is
// a placeholder: it is only checked under --enforce-auth.
func SigV4Authorization(service string) string {
	return "AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/" + service +
		"/aws4_request, SignedHeaders=host;x-amz-date, Signature=0000"
}

// ReadRoutingGolden parses a routing golden file.
func ReadRoutingGolden(path string) ([]RoutingRow, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var (
		rows    []RoutingRow
		section string
	)

	for i, line := range strings.Split(string(b), "\n") {
		trimmed := strings.TrimSpace(line)

		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
			continue
		case strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]"):
			section = strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
			continue
		}

		row, err := parseRoutingRow(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, i+1, err)
		}

		row.Line, row.Section = i+1, section
		rows = append(rows, row)
	}

	return rows, nil
}

func parseRoutingRow(line string) (RoutingRow, error) {
	tokens, err := routingTokens(line)
	if err != nil {
		return RoutingRow{}, err
	}

	arrow := -1

	for i, tok := range tokens {
		if tok == routingArrow {
			arrow = i
			break
		}
	}

	if arrow < routingRequestFields {
		return RoutingRow{}, fmt.Errorf("%w: want <method> <host> <target> ... -> <winner>: %s", ErrBadRoutingRow, line)
	}

	row := RoutingRow{Method: tokens[0], Host: tokens[1], Target: tokens[2], Header: http.Header{}}

	for _, tok := range tokens[routingRequestFields:arrow] {
		if err := row.addRequestToken(tok); err != nil {
			return RoutingRow{}, err
		}
	}

	switch rest := tokens[arrow+1:]; {
	case len(rest) == 1:
		row.Winner = rest[0]
	case len(rest) == 3 && rest[1] == routingExpectedAfter:
		row.Winner, row.ExpectedAfter = rest[0], rest[2]
	default:
		return RoutingRow{}, fmt.Errorf("%w: want -> <winner> [expected-after <route>]: %s", ErrBadRoutingRow, line)
	}

	return row, nil
}

func (r *RoutingRow) addRequestToken(tok string) error {
	if body, ok := strings.CutPrefix(tok, "body="); ok {
		r.Body = body
		return nil
	}

	if svc, ok := strings.CutPrefix(tok, "sigv4="); ok {
		r.Header.Set("Authorization", SigV4Authorization(svc))
		r.Header.Set("X-Amz-Date", sigV4Date)

		return nil
	}

	name, value, ok := strings.Cut(tok, ":")
	if !ok || name == "" {
		return fmt.Errorf("%w: %q is not a header, sigv4= or body= token", ErrBadRoutingRow, tok)
	}

	r.Header.Add(name, value)

	return nil
}

// routingTokens splits line on spaces outside backquotes and drops the quotes.
func routingTokens(line string) ([]string, error) {
	var (
		tokens []string
		cur    strings.Builder
		quoted bool
		inTok  bool
	)

	for _, c := range line {
		switch {
		case c == '`':
			quoted, inTok = !quoted, true
		case c == ' ' && !quoted:
			if inTok {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}

			inTok = false
		default:
			cur.WriteRune(c)

			inTok = true
		}
	}

	if quoted {
		return nil, fmt.Errorf("%w: unclosed backquote: %s", ErrBadRoutingRow, line)
	}

	if inTok {
		tokens = append(tokens, cur.String())
	}

	return tokens, nil
}

// CheckRoutingGolden resolves every row of the golden file at path with winner
// and reports each row whose winner differs. With update it rewrites the
// winner of every row without an expected-after value instead. It returns the
// rows as the file now holds them, so a test can check what they cover.
func CheckRoutingGolden(tb testing.TB, path string, update bool, winner func(RoutingRow) string) []RoutingRow {
	tb.Helper()

	rows, err := ReadRoutingGolden(path)
	if err != nil {
		tb.Fatal(err)
	}

	got := make(map[int]string, len(rows))

	for i := range rows {
		row := &rows[i]
		w := winner(*row)
		got[row.Line] = w

		if w != row.Winner && (!update || row.ExpectedAfter != "") {
			tb.Errorf("%s: winner %s, golden %s", row.Name(), w, row.Winner)
		}
	}

	if !update {
		return rows
	}

	if err := rewriteRoutingGolden(path, rows, got); err != nil {
		tb.Fatal(err)
	}

	for i := range rows {
		if rows[i].ExpectedAfter == "" {
			rows[i].Winner = got[rows[i].Line]
		}
	}

	return rows
}

func rewriteRoutingGolden(path string, rows []RoutingRow, got map[int]string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	lines := strings.Split(string(b), "\n")

	for i := range rows {
		row := &rows[i]
		if row.ExpectedAfter != "" || got[row.Line] == row.Winner {
			continue
		}

		i := row.Line - 1
		head, _, ok := strings.Cut(lines[i], " "+routingArrow+" ")

		if !ok {
			return fmt.Errorf("%w: line %d has no %q", ErrBadRoutingRow, row.Line, routingArrow)
		}

		lines[i] = head + " " + routingArrow + " " + got[row.Line]
	}

	return os.WriteFile(path, []byte(strings.Join(lines, "\n")), routingFileMode) //nolint:gosec // path is the test's own golden file
}

// CheckRoutingCoverage reports each handler no row reaches, so a handler added
// to a server without a golden row fails the test. A row reaches a handler
// when its winner is the handler's type, as the winner funcs print it with %T.
func CheckRoutingCoverage[H any](tb testing.TB, rows []RoutingRow, handlers []H) {
	tb.Helper()

	reached := make(map[string]bool, len(rows))
	for i := range rows {
		reached[rows[i].Winner] = true
	}

	for _, h := range handlers {
		if name := fmt.Sprintf("%T", h); !reached[name] {
			tb.Errorf("no routing golden row reaches %s", name)
		}
	}
}
