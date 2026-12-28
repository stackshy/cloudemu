package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// recorder is every adapter of a Gates at once. It writes down the steps of a
// request in the order they run and refuses at the step named by fail.
type recorder struct {
	steps   []string
	fail    string
	results []Result
	// records are the stages the audit sink records; nil records the handler.
	records []Stage
	calls   []Call
	// slots are the operation slots the authorize stage saw.
	slots []*opdriver.Slot
}

var errRefused = errors.New("refused")

func (g *recorder) step(name string) error {
	g.steps = append(g.steps, name)

	if g.fail == name {
		return errRefused
	}

	return nil
}

type fakeAuth struct{ *recorder }

func (a fakeAuth) Scope(*http.Request, *Call) error { return a.step("auth-scope") }

func (a fakeAuth) Authenticate(r *http.Request, _ *Call) (context.Context, error) {
	ctx := authctx.WithCaller(r.Context(), authctx.Caller{Cloud: "test", Kind: authctx.KindUser, ID: "bob"})

	return ctx, a.step("authenticate")
}

func (g *recorder) Admit(*http.Request, *Call) error { return g.step("admit") }

func (g *recorder) Resolve(r *http.Request, c *Call) (context.Context, scope.Request, error) {
	c.Resource = r.URL.Path

	return scope.WithRegion(r.Context(), "here"), scope.Request{Region: "here"}, g.step("scope")
}

func (g *recorder) Authorize(r *http.Request, c *Call) (context.Context, error) {
	g.calls = append(g.calls, *c)
	g.slots = append(g.slots, opdriver.SlotFrom(r.Context()))

	return r.Context(), g.step("authorize")
}

type fakeCheck struct {
	*recorder
	name string
}

func (f fakeCheck) Check(context.Context, *Call) error { return f.step(f.name) }

func (g *recorder) Records(s Stage) bool {
	if g.records == nil {
		return s == StageHandler
	}

	return slices.Contains(g.records, s)
}

func (g *recorder) Begin(*http.Request, *Call) func(Result) {
	_ = g.step("audit-begin")

	return func(res Result) {
		_ = g.step("audit-end")
		g.results = append(g.results, res)
	}
}

func (g *recorder) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	_ = g.step("write-error")
	wire.NoteError(w, "Refused", err.Error())
	w.WriteHeader(http.StatusForbidden)
}

func (g *recorder) WriteNotImplemented(w http.ResponseWriter, _ *http.Request) {
	_ = g.step("write-not-implemented")
	w.WriteHeader(http.StatusNotImplemented)
}

const testScheme AuthScheme = "test"

// gates puts g behind every stage, with authentication on.
func (g *recorder) gates() Gates {
	return Gates{
		Cloud: "test", Clock: config.NewFakeClock(config.NewOptions().Clock.Now()), Codec: g,
		Normalizers: []Normalizer{func(r *http.Request) *http.Request { _ = g.step("normalize"); return r }},
		EnforceAuth: true, DefaultAuth: testScheme, Authenticators: map[AuthScheme]Authenticator{testScheme: fakeAuth{g}},
		Admit: g, Scope: g, Authorize: g, Containers: fakeCheck{g, "containers"}, Locks: fakeCheck{g, "locks"}, Audit: g,
	}
}

// testGates are gates that let everything through.
func testGates() Gates {
	g := (&recorder{}).gates()
	g.EnforceAuth = false

	return g
}

// routed serves the routes it is given and records that it ran.
type routed struct {
	routes []Route
	serve  http.HandlerFunc
}

func (h *routed) Routes() []Route { return h.routes }

func (h *routed) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.serve(w, r) }

func onPath(p string) func(*http.Request) bool {
	return func(r *http.Request) bool { return r.URL.Path == p }
}

func do(h http.Handler, ctx context.Context, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, target, http.NoBody))

	return w
}

// TestPipelineStageOrder pins the one stage order of every cloud: what runs,
// in which order, and what a refusal at each stage skips.
func TestPipelineStageOrder(t *testing.T) {
	all := []string{
		"normalize", "probe", "auth-scope", "authenticate", "admit", "scope", "probe", "authorize", "containers", "locks",
		"audit-begin", "handler", "audit-end",
	}

	upTo := func(name string, more ...string) []string {
		return append(slices.Clone(all[:slices.Index(all, name)+1]), more...)
	}

	without := func(steps []string, names ...string) []string {
		return slices.DeleteFunc(slices.Clone(steps), func(s string) bool { return slices.Contains(names, s) })
	}

	tests := []struct {
		name, path, fail string
		noAuth           bool
		records          []Stage
		want             []string
		status           int
	}{
		{name: "served", path: "/group", want: all, status: http.StatusOK},
		{
			name: "authentication off keeps scoped credentials", path: "/group", noAuth: true, status: http.StatusOK,
			want: without(all, "authenticate"),
		},
		{
			name: "public route", path: "/public", status: http.StatusOK,
			want: without(all, "authenticate", "probe"),
		},
		{
			name: "unknown route after admit", path: "/unknown", status: http.StatusNotImplemented,
			want: without(upTo("admit", "write-not-implemented"), "probe"),
		},
		{
			name: "unknown route authenticates first", path: "/unknown", fail: "authenticate", status: http.StatusForbidden,
			want: without(upTo("authenticate", "write-error"), "probe"),
		},
		{name: "scoped credential refused", path: "/group", fail: "auth-scope", want: upTo("auth-scope", "write-error"), status: http.StatusForbidden},
		{name: "admit refused", path: "/group", fail: "admit", want: upTo("admit", "write-error"), status: http.StatusForbidden},
		{name: "scope refused", path: "/group", fail: "scope", want: upTo("scope", "write-error"), status: http.StatusForbidden},
		{
			name: "no member of the group", path: "/group", fail: "probe", status: http.StatusNotImplemented,
			want: upTo("admit", "write-not-implemented"),
		},
		{name: "authorize refused", path: "/group", fail: "authorize", want: upTo("authorize", "write-error"), status: http.StatusForbidden},
		{name: "containers refused", path: "/group", fail: "containers", want: upTo("containers", "write-error"), status: http.StatusForbidden},
		{name: "locks refused", path: "/group", fail: "locks", want: upTo("locks", "write-error"), status: http.StatusForbidden},
		{
			name: "recorded refusal", path: "/group", fail: "locks", records: []Stage{StageLocks}, status: http.StatusForbidden,
			want: upTo("locks", "audit-begin", "write-error", "audit-end"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := &recorder{fail: tc.fail, records: tc.records}
			gates := g.gates()
			gates.EnforceAuth = !tc.noAuth

			probe := func(*http.Request) bool { return g.step("probe") == nil }
			h := &routed{
				routes: []Route{
					{Service: "a", Match: Match{PathPrefix: "/group"}, Group: "g", Probe: probe},
					{Service: "b", Owns: onPath("/public"), Public: func(*http.Request) bool { return true }},
				},
				serve: func(w http.ResponseWriter, _ *http.Request) { _ = g.step("handler"); w.WriteHeader(http.StatusOK) },
			}

			w := do(MustNew(gates, h), t.Context(), http.MethodGet, tc.path)

			if !slices.Equal(g.steps, tc.want) {
				t.Errorf("steps = %v\nwant    %v", g.steps, tc.want)
			}

			if w.Code != tc.status {
				t.Errorf("status = %d, want %d", w.Code, tc.status)
			}
		})
	}
}

// TestChooseAuthenticatesAnotherRoute: when the scope moves a request of a
// group from a public member to a private one, the private one still needs
// credentials.
func TestChooseAuthenticatesAnotherRoute(t *testing.T) {
	g := &recorder{fail: "authenticate"}
	asked := 0
	h := &routed{
		routes: []Route{
			{Service: "open", Match: Match{PathPrefix: "/group"}, Group: "g", Public: Always,
				Probe: func(*http.Request) bool { asked++; return asked == 1 }},
			{Service: "private", Match: Match{PathPrefix: "/group"}, Group: "g"},
		},
		serve: func(http.ResponseWriter, *http.Request) { t.Error("the private member served an anonymous request") },
	}

	if w := do(MustNew(g.gates(), h), t.Context(), http.MethodGet, "/group"); w.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", w.Code)
	}
}

// TestRouterFollowsScope: a cloud with a set of handlers per region routes
// again with the handlers of the region the scope names, before it authorizes.
func TestRouterFollowsScope(t *testing.T) {
	g := &recorder{}
	served := ""
	home := &routed{
		routes: []Route{{Service: "a", Owns: onPath("/thing")}},
		serve:  func(http.ResponseWriter, *http.Request) { served = "home" },
	}
	here := &routed{
		routes: []Route{{Service: "a", Owns: onPath("/thing")}},
		serve:  func(http.ResponseWriter, *http.Request) { served = "here" },
	}

	rt, err := NewRouter([]Handler{here})
	if err != nil {
		t.Fatal(err)
	}

	gates := g.gates()
	gates.Router = func(r *http.Request) *Router {
		if req, _ := scope.FromContext(r.Context()); req.Region == "here" {
			return rt
		}

		return nil
	}

	do(MustNew(gates, home), t.Context(), http.MethodGet, "/thing")

	if served != "here" || len(g.calls) != 1 || g.calls[0].Handler != Handler(here) {
		t.Errorf("served by %q, authorized %+v, want the handler of the scope", served, g.calls)
	}
}

// TestPipelineCall: the later stages read the operation, resource, scope and
// caller the earlier ones found.
func TestPipelineCall(t *testing.T) {
	g := &recorder{}
	h := &routed{
		routes: []Route{{Service: "a", Operation: "GetThing", Owns: onPath("/thing")}},
		serve: func(_ http.ResponseWriter, r *http.Request) {
			if c, ok := authctx.CallerFrom(r.Context()); !ok || c.ID != "bob" {
				t.Errorf("caller of the handler = %+v, %v", c, ok)
			}
		},
	}

	do(MustNew(g.gates(), h), t.Context(), http.MethodGet, "/thing")

	if len(g.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(g.calls))
	}

	c := g.calls[0]
	if c.Operation != "GetThing" || c.Resource != "/thing" || c.Scope.Region != "here" || c.Caller.ID != "bob" || c.Internal ||
		c.Route.Service != "a" || c.Handler != Handler(h) || c.Stage != StageAuthorize {
		t.Errorf("call = %+v", c)
	}
}

// TestPipelineResult: the audit stage gets the status and the noted error of
// the handler or of the stage that refused.
func TestPipelineResult(t *testing.T) {
	tests := []struct {
		name, fail string
		serve      http.HandlerFunc
		want       Result
	}{
		{
			name: "silent handler", serve: func(http.ResponseWriter, *http.Request) {},
			want: Result{Status: http.StatusOK, Stage: StageHandler},
		},
		{
			name: "handler error", want: Result{Status: http.StatusNotFound, ErrorCode: "Gone", ErrorMessage: "no", Stage: StageHandler},
			serve: func(w http.ResponseWriter, _ *http.Request) {
				wire.NoteError(w, "Gone", "no")
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusNotFound)
			},
		},
		{
			name: "refused", fail: "containers",
			want: Result{Status: http.StatusForbidden, ErrorCode: "Refused", ErrorMessage: "refused", Stage: StageContainers},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := &recorder{fail: tc.fail, records: []Stage{StageHandler, StageContainers}}
			h := &routed{routes: []Route{{Service: "a", Owns: onPath("/x")}}, serve: tc.serve}

			do(MustNew(g.gates(), h), t.Context(), http.MethodPut, "/x")

			if len(g.results) != 1 || g.results[0] != tc.want {
				t.Errorf("results = %+v, want %+v", g.results, tc.want)
			}
		})
	}
}

// TestRouteCodecWritesStageErrors: a refusal is written by the codec of the
// route that was refused.
func TestRouteCodecWritesStageErrors(t *testing.T) {
	g, own := &recorder{fail: "locks"}, &recorder{}
	h := &routed{routes: []Route{{Service: "a", Owns: onPath("/x"), Codec: own}}}

	do(MustNew(g.gates(), h), t.Context(), http.MethodPut, "/x")

	if !slices.Equal(own.steps, []string{"write-error"}) || slices.Contains(g.steps, "write-error") {
		t.Errorf("route codec = %v, cloud codec = %v", own.steps, g.steps)
	}
}

// TestInternalDispatchGetsOwnSlot: a sub-request, as a deployment sends for
// each of its resources, fills its own operation slot and not its parent's,
// keeps the parent's caller and runs every stage but authenticate.
func TestInternalDispatchGetsOwnSlot(t *testing.T) {
	g := &recorder{}
	ref := &InternalRef{}

	var slots []*opdriver.Slot

	counted := 0
	h := &routed{routes: []Route{{Service: "a", Match: Match{PathPrefix: "/r/"}}}}
	h.serve = func(_ http.ResponseWriter, r *http.Request) {
		slot := opdriver.SlotFrom(r.Context())
		slots = append(slots, slot)

		if err := intercept.PerRequest(r.Context(), "limit", func() error { counted++; return nil }); err != nil {
			t.Error(err)
		}

		if r.Method == http.MethodPut {
			slot.Fill(opdriver.Operation{Name: "inner"})
			return
		}

		g.steps = nil

		if w := do(ref, r.Context(), http.MethodPut, "/r/inner"); w.Code != http.StatusOK {
			t.Errorf("sub-request status = %d", w.Code)
		}

		if op, ok := slot.Operation(); ok {
			t.Errorf("the sub-request filled its parent's slot with %q", op.Name)
		}
	}

	srv := MustNew(g.gates(), h)
	ref.Set(srv)
	do(srv, t.Context(), http.MethodGet, "/r/outer")

	if len(slots) != 2 || slots[0] == nil || slots[1] == nil || slots[0] == slots[1] {
		t.Fatalf("slots = %v, want one for each request", slots)
	}

	if !slices.Equal(g.slots, slots) {
		t.Errorf("slots of the authorize stage = %v, want those of the handler, %v", g.slots, slots)
	}

	if counted != 1 {
		t.Errorf("a per-request limit counted the request and its sub-request %d times, want once", counted)
	}

	if op, ok := slots[1].Operation(); !ok || op.Name != "inner" {
		t.Errorf("inner slot = %q, %v, want the inner operation", op.Name, ok)
	}

	want := []string{
		"normalize", "admit", "scope", "authorize", "containers", "locks", "audit-begin", "audit-end", // the sub-request
		"audit-end", // its parent
	}
	if !slices.Equal(g.steps, want) {
		t.Errorf("steps = %v\nwant    %v", g.steps, want)
	}

	if c := g.calls[1]; !c.Internal || c.Caller.ID != "bob" {
		t.Errorf("inner call = %+v, want an internal one by bob", c)
	}
}

// TestInnerAudit: WithInnerAudit(false) keeps a sub-request out of the audit
// log, reaches no request below it, and means nothing to an external one.
func TestInnerAudit(t *testing.T) {
	g := &recorder{}
	h := &routed{routes: []Route{{Service: "a", Match: Match{PathPrefix: "/r/"}}}}

	var srv *Server

	h.serve = func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/r/middle" {
			do(srv.Internal(), r.Context(), http.MethodPut, "/r/leaf")
		}
	}

	srv = MustNew(g.gates(), h)

	for _, tc := range []struct {
		name string
		h    http.Handler
		ctx  context.Context
		path string
		want int
	}{
		{"unmarked", srv.Internal(), t.Context(), "/r/leaf", 1},
		{"recorded", srv.Internal(), WithInnerAudit(t.Context(), true), "/r/leaf", 1},
		{"not recorded", srv.Internal(), WithInnerAudit(t.Context(), false), "/r/leaf", 0},
		{"below", srv.Internal(), WithInnerAudit(t.Context(), false), "/r/middle", 1},
		{"external", srv, WithInnerAudit(t.Context(), false), "/r/leaf", 1},
	} {
		g.results = nil

		do(tc.h, tc.ctx, http.MethodPut, tc.path)

		if len(g.results) != tc.want {
			t.Errorf("%s: %d records, want %d", tc.name, len(g.results), tc.want)
		}
	}
}

// TestMountRunsItsOwnStages: a request under a mount runs every stage of the
// mounted server and none of the outer one, a sub-request of the outer server
// included, which the mounted server authenticates like any other.
func TestMountRunsItsOwnStages(t *testing.T) {
	outer, inner := &recorder{}, &recorder{}
	serve := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }

	in := MustNew(inner.gates(), &routed{routes: []Route{{Service: "in", Match: Match{PathPrefix: "/m/"}}}, serve: serve})

	g := outer.gates()
	g.Normalizers = append(g.Normalizers, func(r *http.Request) *http.Request {
		if r.URL.Path != "/alias" {
			return r
		}

		out := r.Clone(r.Context())
		out.URL.Path = "/m/x"

		return out
	})

	out := MustNew(g, Mounted("in", inner, in, Match{PathPrefix: "/m/"}, Match{Template: "/t/{id}/end"}))

	if _, r, _ := out.Resolve(httptest.NewRequest(http.MethodGet, "/t/x/end", http.NoBody)); r != nil {
		t.Errorf("the mounted server resolves /t/x/end to its route %+v, want none", r.Match)
	}

	if rec := do(out, t.Context(), http.MethodGet, "/t/x"); rec.Code == http.StatusTeapot || len(outer.steps) == 0 {
		t.Errorf("/t/x: status %d, outer stages %v, want the outer server's answer", rec.Code, outer.steps)
	}

	for name, h := range map[string]http.Handler{"outside": out, "sub-request": out.Internal()} {
		outer.steps, inner.steps = nil, nil

		if rec := do(h, t.Context(), http.MethodGet, "/m/x"); rec.Code != http.StatusTeapot {
			t.Errorf("%s: status %d, want the mounted handler's", name, rec.Code)
		}

		if len(outer.steps) != 0 {
			t.Errorf("%s: the outer server ran %v", name, outer.steps)
		}

		if !slices.Contains(inner.steps, "authenticate") {
			t.Errorf("%s: the mounted server ran %v, want authenticate among them", name, inner.steps)
		}
	}

	inner.steps = nil

	if rec := do(out, t.Context(), http.MethodGet, "/alias"); rec.Code != http.StatusNotImplemented || len(inner.steps) != 0 {
		t.Errorf("a path a normalizer moved under the mount: status %d, mounted stages %v, want 501 and none", rec.Code, inner.steps)
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/m/x", http.NoBody)
	if _, route, h := out.Resolve(req); route == nil || route.Mount != nil || h == nil {
		t.Errorf("Resolve gives route %+v and handler %T, want the mounted server's", route, h)
	}
}

// TestMountTakesOnlyAPrefix: what a mount would ignore is an error.
func TestMountTakesOnlyAPrefix(t *testing.T) {
	in := MustNew(testGates(), &routed{routes: []Route{{Service: "in", Match: Match{PathPrefix: "/m/"}}}})

	for name, r := range map[string]Route{
		"no prefix": {Match: Match{Template: "/m/**"}},
		"host":      {Match: Match{PathPrefix: "/m/", Hosts: []string{"a"}}},
		"method":    {Match: Match{PathPrefix: "/m/", Methods: []string{http.MethodGet}}},
		"owns":      {Match: Match{PathPrefix: "/m/"}, Owns: onPath("/m/x")},
		"public":    {Match: Match{PathPrefix: "/m/"}, Public: Always},
	} {
		r.Service, r.Mount = "in", in

		if _, err := New(testGates(), &routed{routes: []Route{r}}); !errors.Is(err, ErrBadRoute) {
			t.Errorf("%s: error %v, want ErrBadRoute", name, err)
		}
	}
}

func TestInternalRefBeforeSet(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("an unset InternalRef served a request")
		}
	}()

	do(&InternalRef{}, t.Context(), http.MethodGet, "/")
}

// TestServerHasNoHookSetters: a cloud plugs into the server through Gates
// only, so no method installs a hook afterwards.
func TestServerHasNoHookSetters(t *testing.T) {
	for _, v := range []any{&Server{}, &Pipeline{}, &Router{}} {
		typ := reflect.TypeOf(v)
		for i := range typ.NumMethod() {
			if name := typ.Method(i).Name; strings.HasPrefix(name, "Set") {
				t.Errorf("%v has %s: put the adapter in Gates instead", typ, name)
			}
		}
	}
}

// TestNoopAdapterNeedsDeferral: a cloud that skips authorization or audit
// names the Deferrals row that says so.
func TestNoopAdapterNeedsDeferral(t *testing.T) {
	for name, change := range map[string]func(g *Gates, row string){
		"authorize": func(g *Gates, row string) { g.Authorize = AuthorizationNotModeled{Deferral: row} },
		"audit":     func(g *Gates, row string) { g.Audit = NoAudit{Deferral: row} },
	} {
		g := testGates()

		change(&g, "")

		if _, err := New(g); !errors.Is(err, errNoDeferral) {
			t.Errorf("%s without a row: %v, want %v", name, err, errNoDeferral)
		}

		change(&g, "D1-def-x")

		if _, err := New(g); err != nil {
			t.Errorf("%s with a row: %v", name, err)
		}
	}
}

// TestResultSizesAndTimes: the result of a request holds what the handler read
// of the body, what the response sent, and when it started and ended.
func TestResultSizesAndTimes(t *testing.T) {
	clock := config.NewFakeClock(time.Unix(0, 0))
	g := &recorder{}
	gates := g.gates()
	gates.EnforceAuth, gates.Clock = false, clock

	h := &routed{
		routes: []Route{{Service: "a", Owns: onPath("/x")}},
		serve: func(w http.ResponseWriter, r *http.Request) {
			_, _ = r.Body.Read(make([]byte, 3))

			clock.Advance(time.Second)

			_, _ = w.Write([]byte("1234"))
			_, _ = io.Copy(w, strings.NewReader("567"))

			clock.Advance(time.Second)
		},
	}

	MustNew(gates, h).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/x", strings.NewReader("abcde")))

	want := Result{
		Status: http.StatusOK, Stage: StageHandler, BytesReceived: 3, BytesSent: 7, FirstByte: time.Second, Total: 2 * time.Second,
	}
	if len(g.results) != 1 || g.results[0] != want {
		t.Errorf("results = %+v, want %+v", g.results, want)
	}
}

// hijackable is a response writer whose connection can be taken over.
type hijackable struct {
	*httptest.ResponseRecorder
	hijacked bool
}

func (h *hijackable) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true

	return nil, nil, nil
}

// TestResultWriterForwards: the writer a handler gets still flushes, copies
// and hands over the connection.
func TestResultWriterForwards(t *testing.T) {
	below := &hijackable{ResponseRecorder: httptest.NewRecorder()}
	w := newResultWriter(below, config.NewFakeClock(time.Unix(0, 0)))

	if _, err := w.ReadFrom(strings.NewReader("body")); err != nil || below.Body.String() != "body" {
		t.Errorf("ReadFrom: %v, body %q", err, below.Body)
	}

	w.Flush()

	if !below.Flushed || w.status != http.StatusOK {
		t.Errorf("flushed %v, status %d", below.Flushed, w.status)
	}

	w = newResultWriter(below, config.NewFakeClock(time.Unix(0, 0)))

	if _, _, err := http.NewResponseController(w).Hijack(); err != nil || !below.hijacked {
		t.Errorf("Hijack: %v, reached the writer below: %v", err, below.hijacked)
	}

	if got := w.result(StageHandler).Status; got != http.StatusSwitchingProtocols {
		t.Errorf("status of a hijacked response = %d", got)
	}
}
