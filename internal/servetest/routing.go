package servetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// RoutingRow is one probe of a routing golden file: a request and the route
// that answers it. Each cloud's server package keeps one file,
// testdata/routing_golden.txt, so a change to any routing rule shows up as a
// diff of that file.
//
// The file format, one row per line:
//
//	# comment
//	[section]
//	<method> <host> <target> [<Header>:<value>]... [sigv4=<service>] [body=<body>] -> <winner> [expected-after <route>] [public <why>]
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
//
// public marks a request the real cloud answers without credentials, and why
// says which rule of that cloud makes it so. Every other row must be refused
// under --enforce-auth (CheckRoutesNeedAuth).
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
	Public        string
}

// ErrBadRoutingRow means a routing golden line breaks the format.
var ErrBadRoutingRow = errors.New("servetest: bad routing golden row")

const (
	routingArrow         = "->"
	routingExpectedAfter = "expected-after"
	routingPublic        = "public"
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

	if err := row.addAnswerTokens(tokens[arrow+1:]); err != nil {
		return RoutingRow{}, fmt.Errorf("%w: %s", err, line)
	}

	return row, nil
}

// addAnswerTokens reads what follows the arrow: the winner and its optional
// expected-after and public pairs, in that order.
func (r *RoutingRow) addAnswerTokens(tokens []string) error {
	errAnswer := fmt.Errorf("%w: want -> <winner> [expected-after <route>] [public <why>]", ErrBadRoutingRow)

	if len(tokens) == 0 {
		return errAnswer
	}

	r.Winner = tokens[0]
	rest := tokens[1:]

	for _, pair := range []struct {
		word string
		to   *string
	}{{routingExpectedAfter, &r.ExpectedAfter}, {routingPublic, &r.Public}} {
		if len(rest) > 1 && rest[0] == pair.word && rest[1] != "" {
			*pair.to, rest = rest[1], rest[2:]
		}
	}

	if len(rest) != 0 {
		return errAnswer
	}

	return nil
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
		head, answer, ok := strings.Cut(lines[i], " "+routingArrow+" ")

		if !ok {
			return fmt.Errorf("%w: line %d has no %q", ErrBadRoutingRow, row.Line, routingArrow)
		}

		_, public, marked := strings.Cut(answer, " "+routingPublic+" ")
		lines[i] = head + " " + routingArrow + " " + got[row.Line]

		if marked {
			lines[i] += " " + routingPublic + " " + public
		}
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

// CheckRoutesNeedAuth sends every row to a cloud's server h, built with auth
// enforced, once without credentials and, when the row carries a signature,
// once with its placeholder signature. Each must be refused with 401, 403 or
// the 400 of a JSON protocol that names the sign-in error, so a path the auth
// gate lets through, or a handler outside the gate, fails.
// A row marked public must be answered: a refused one is a stale mark or a
// gate stricter than the cloud. serve sends one row to the listener,
// so the caller fills placeholders.
func CheckRoutesNeedAuth(tb testing.TB, rows []RoutingRow, serve func(RoutingRow) *httptest.ResponseRecorder) {
	tb.Helper()

	for i := range rows {
		probes := rows[i].uncredentialed()
		for j := range probes {
			probe := &probes[j]
			rec := serve(*probe)
			status, refused := rec.Code, refusedSignIn(rec)

			switch {
			case !refused && probe.Public == "":
				tb.Errorf("%s: answered %d without valid credentials under --enforce-auth, want 401, 403 or a JSON sign-in error. Put the route "+
					"behind the auth gate; only a request the real cloud answers to anyone is marked public", probe.Name(), status)
			case refused && probe.Public != "":
				tb.Errorf("%s: marked public (%s) but refused with %d", probe.Name(), probe.Public, status)
			}
		}
	}
}

// refusedSignIn reports whether the answer refuses the caller. The AWS JSON
// protocols do it with 400, so there the error type decides.
func refusedSignIn(rec *httptest.ResponseRecorder) bool {
	switch rec.Code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return true
	case http.StatusBadRequest:
		return slices.Contains([]string{
			"MissingAuthenticationTokenException", "IncompleteSignatureException",
			"InvalidSignatureException", "UnrecognizedClientException",
		}, rec.Header().Get("X-Amzn-Errortype"))
	default:
		return false
	}
}

// uncredentialed returns the row without credentials and, for a signed row,
// also the row as written, which keeps the credential scope routing reads.
func (r *RoutingRow) uncredentialed() []RoutingRow {
	bare := *r
	bare.Header = r.Header.Clone()
	bare.Header.Del("Authorization")
	bare.Header.Del("X-Amz-Date")

	if r.Header.Get("Authorization") == "" {
		return []RoutingRow{bare}
	}

	return []RoutingRow{bare, *r}
}

// CatchAllFile lists, relative to the repository root, the requests no handler
// owns that a handler still claims today: <cloud>/<probe>/<handler type>,
// issue, owner commit and why, tab-separated, sorted. The fix of a catch-all
// removes its line; the file only shrinks.
const CatchAllFile = "server/serverkit/testdata/catch_all.txt"

const catchAllFields = 4

// ErrBadCatchAll means a line of CatchAllFile breaks the format.
var ErrBadCatchAll = errors.New("servetest: bad catch-all line")

// Claims reports whether a route of h claims r, on a router that holds h alone.
// A form post has its form parsed first, as the AWS query normalizer does. The
// body of r stays readable.
func Claims(h server.Handler, r *http.Request) bool {
	return claimedBy(h, r) != nil
}

// Public reports whether the route of h that claims r serves it without
// credentials.
func Public(h server.Handler, r *http.Request) bool {
	route := claimedBy(h, r)

	return route != nil && route.Public != nil && route.Public(r)
}

// Refuse returns how the route of h that claims r writes err, an error raised
// before the handler runs.
func Refuse(h server.Handler, r *http.Request, err error) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	claimedBy(h, r).Codec.WriteError(rec, r, err)

	return rec
}

// Deny is Refuse for an IAM denial with msg.
func Deny(h server.Handler, r *http.Request, msg string) *httptest.ResponseRecorder {
	return Refuse(h, r, cerrors.NewReason(cerrors.PermissionDenied, sigv4.ReasonAccessDenied, msg))
}

// claimedBy returns the route of h that claims r, or nil.
func claimedBy(h server.Handler, r *http.Request) *server.Route {
	rt, err := server.NewRouter([]server.Handler{h}, parseForm)
	if err != nil {
		panic(err) // the handler declares a bad route
	}

	_, route, _ := rt.Resolve(r)

	return route
}

// parseForm returns r with the form of a form post parsed and its body whole.
func parseForm(r *http.Request) *http.Request {
	if !awsquery.IsFormPost(r) || r.PostForm != nil {
		return r
	}

	body, err := server.PeekBody(r, math.MaxInt64)
	if err != nil {
		return r
	}

	out := r.Clone(r.Context())
	out.Body = io.NopCloser(bytes.NewReader(body))

	if out.ParseForm() != nil {
		return r
	}

	out.Body = r.Body

	return out
}

// CheckNoCatchAll asks every handler of a cloud's server whether one of its
// routes claims each probe, a request no handler owns (a service, namespace or
// API that does not exist). A claim is a catch-all: the cloud's not-implemented
// answer must reach that request. Each handler is asked on its own, so a greedy
// handler behind another one is found too. A claim CatchAllFile does not list
// fails, and so does a listed claim of this cloud that no longer happens.
//
// storage names the probes whose path may be a path-style storage URL, whose
// first segment is any bucket, container or account name. On these the one
// Catchall route of the cloud's object store may claim the request; it
// answers that the bucket does not exist, as the real store does.
//
// probe builds a fresh request per call.
func CheckNoCatchAll(tb testing.TB, cloud string, handlers []server.Handler, probes map[string]func() *http.Request, storage ...string) {
	tb.Helper()

	known, err := readCatchAlls()
	if err != nil {
		tb.Fatal(err)
	}

	claimed := map[string]bool{}

	for name, probe := range probes {
		for _, h := range handlers {
			route := claimedBy(h, probe())
			if route == nil || isStorageAnswer(route, name, storage) {
				continue
			}

			key := cloud + "/" + name + "/" + fmt.Sprintf("%T", h)
			claimed[key] = true

			if !known[key] {
				tb.Errorf("%T claims the probe %s (%s), a request no %s handler owns: its %s route is too wide "+
					"and an unknown route gets the cloud's not-implemented answer (contract 1, Router). Narrow the route; "+
					"%s lists only the catch-alls an open issue owns",
					h, name, describeProbe(probe()), cloud, route.Service, CatchAllFile)
			}
		}
	}

	for key := range known {
		if strings.HasPrefix(key, cloud+"/") && !claimed[key] {
			tb.Errorf("%s: %s no longer claims its probe: remove the line", CatchAllFile, key)
		}
	}
}

// isStorageAnswer reports whether route is an object store's catch-all and
// probe one it may answer.
func isStorageAnswer(route *server.Route, probe string, storage []string) bool {
	return route.Catchall && slices.Contains(storage, probe)
}

// wirePackages is where the codec of a protocol lives.
const wirePackages = "github.com/stackshy/cloudemu/v2/server/wire/"

// CheckCodecs reports every route without a codec, and every codec that is not
// one of server/wire, unless own lists its type: a handler may supply a codec
// only when the error body is provider state.
func CheckCodecs(tb testing.TB, handlers []server.Handler, own ...string) {
	tb.Helper()

	unused := map[string]bool{}
	for _, name := range own {
		unused[name] = true
	}

	for _, h := range handlers {
		routes := h.Routes()
		for i := range routes {
			codec := routes[i].Codec
			if pick, ok := codec.(server.PickCodec); ok {
				codec = pick(httptest.NewRequestWithContext(tb.Context(), http.MethodGet, "/", http.NoBody))
			}

			if codec == nil {
				tb.Errorf("%T: a route of %s has no codec", h, routes[i].Service)

				continue
			}

			typ := reflect.TypeOf(codec)
			for typ.Kind() == reflect.Pointer {
				typ = typ.Elem()
			}

			delete(unused, typ.String())

			if !strings.HasPrefix(typ.PkgPath(), wirePackages) && !slices.Contains(own, typ.String()) {
				tb.Errorf("%T: codec %s is not from server/wire", h, typ)
			}
		}
	}

	for name := range unused {
		tb.Errorf("no route uses the listed codec %s: remove it", name)
	}
}

// CheckBodyIntact sends a body larger than any routing peek limit through the
// routes of every handler and reports each one that leaves it truncated. Form
// posts are left out: the query normalizer reads those.
func CheckBodyIntact(tb testing.TB, handlers []server.Handler) {
	tb.Helper()

	// Valid JSON, so a peek that parses it keeps going.
	body := []byte(`{"pad":"` + strings.Repeat("a", bigBody) + `"}`)

	// Request shapes that reach each body-reading route of every cloud.
	shapes := []struct{ method, path, ctype string }{
		{http.MethodPost, "/TagResource", contentJSON},
		{http.MethodPost, "/UntagResource", contentJSON},
		{http.MethodPost, "/ListTagsForResource", contentJSON},
		{http.MethodPost, "/", "application/x-amz-json-1.1"},
		{http.MethodPost, "/v1/projects/p/locations/l/instances", contentJSON},
		{http.MethodPost, "/v1/projects/p/instances", contentJSON},
		{http.MethodPost, "/v1/projects/p/locations/l/clusters", contentJSON},
		{http.MethodPost, "/v1/projects/p/locations/l/repositories", contentJSON},
		{http.MethodPost, "/v1/projects/p/locations/us-central1-a/instances", contentJSON},
		{http.MethodPost, "/v1/projects/p/locations/l/backupPlans", contentJSON},
		{http.MethodPost, "/v1/projects/p/instances/i/databases", contentJSON},
		{http.MethodPost, "/v1/projects/p/locations/l/endpoints", contentJSON},
		{http.MethodPut, "/bucket/key", "application/octet-stream"},
	}

	for _, h := range handlers {
		for _, sh := range shapes {
			req := httptest.NewRequestWithContext(tb.Context(), sh.method, sh.path, bytes.NewReader(body))
			req.Header.Set("Content-Type", sh.ctype)

			claimedBy(h, req)

			got, err := io.ReadAll(req.Body)
			if err != nil || !bytes.Equal(got, body) {
				tb.Errorf("%T: %s %s left %d of %d body bytes (err %v)", h, sh.method, sh.path, len(got), len(body), err)
			}
		}
	}
}

const (
	contentJSON = "application/json"
	// bigBody is more than every peek limit; the largest is 8 MiB.
	bigBody = 9 << 20
)

func describeProbe(r *http.Request) string {
	s := r.Method + " " + r.Host + r.URL.RequestURI()
	if t := r.Header.Get("X-Amz-Target"); t != "" {
		s += " X-Amz-Target:" + t
	}

	return s
}

// readCatchAlls returns the keys of CatchAllFile.
func readCatchAlls() (map[string]bool, error) {
	root, err := RepoRoot()
	if err != nil {
		return nil, err
	}

	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(CatchAllFile)))
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for i, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if f := strings.Split(line, "\t"); len(f) == catchAllFields && f[0] != "" {
			out[f[0]] = true

			continue
		}

		return nil, fmt.Errorf("%w: %s:%d: want <cloud>/<probe>/<handler>, issue, owner and why", ErrBadCatchAll,
			CatchAllFile, i+1)
	}

	return out, nil
}

// NoHandler is how a winner func names a request no route claims: the %T of a
// nil handler.
const NoHandler = "<nil>"
