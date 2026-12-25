package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// Normalizer rewrites a request before routing. It returns r itself or a
// rewritten clone and never writes a response.
type Normalizer func(*http.Request) *http.Request

var (
	// ErrBadRoute means a handler declares no routes or a route that breaks
	// the rules of Route and Match.
	ErrBadRoute = errors.New("server: bad route")
	// ErrRouteOverlap means two routes in one tier declare the same keys for a
	// common method, so neither would be the clear winner.
	ErrRouteOverlap = errors.New("server: routes overlap")
)

// Tiers in the order Resolve consults them. A route sits in the tier of the
// strongest key it sets. Mounts and gRPC services get their own tiers when
// they are declared.
const (
	tierHosts    = iota // Match.Hosts
	tierSigning         // Match.SigningName, TargetPrefix or QueryVersion
	tierARM             // Match.ARM
	tierPath            // Match.Template or PathPrefix
	tierOwns            // Route.Owns alone, in declared order
	tierCatchall        // Route.Catchall, in declared order
	tierCount
)

// Router picks the handler for a request from the routes the handlers
// declare. Inside a tier the most specific route wins; routes with the same
// specificity keep their declared order.
type Router struct {
	tiers       [tierCount][]*entry
	normalizers []Normalizer
	// pathIndex maps a first path segment to the path-tier routes whose
	// pattern starts with it; pathOther holds the rest. Both hold indexes into
	// tiers[tierPath], ascending.
	pathIndex map[string][]int
	pathOther []int
}

// entry is one declared route with what the router derives from it.
type entry struct {
	route   Route
	handler Handler
	tier    int
	tmpl    template
	hasTmpl bool
	rank    rank
	order   int
}

// NewRouter builds a router from the routes of hs, in that order. Every
// handler must be a RouteDeclarer. ns run once, in order, before each
// Resolve.
func NewRouter(hs []Handler, ns ...Normalizer) (*Router, error) {
	var tiers [tierCount][]*entry

	order := 0

	for _, h := range hs {
		d, ok := h.(RouteDeclarer)
		if !ok || len(d.Routes()) == 0 {
			return nil, fmt.Errorf("%w: %T declares no routes", ErrBadRoute, h)
		}

		routes := d.Routes()
		for i := range routes {
			e, err := newEntry(&routes[i], h, order)
			if err != nil {
				return nil, fmt.Errorf("%T: %w", h, err)
			}

			tiers[e.tier] = append(tiers[e.tier], e)
			order++
		}
	}

	for _, es := range tiers {
		sort.SliceStable(es, func(i, j int) bool { return es[i].rank.before(&es[j].rank) })
	}

	if err := checkOverlap(&tiers); err != nil {
		return nil, err
	}

	index, other := indexPaths(tiers[tierPath])

	return &Router{tiers: tiers, normalizers: ns, pathIndex: index, pathOther: other}, nil
}

// Resolve runs the normalizers and returns the request they produced, the
// route that claims it and that route's handler. Both are nil when no route
// claims the request.
func (rt *Router) Resolve(r *http.Request) (*http.Request, *Route, Handler) {
	for _, n := range rt.normalizers {
		r = n(r)
	}

	k := newRequestKeys(r)

	for t := range rt.tiers {
		if e := rt.resolveTier(t, k); e != nil {
			return r, &e.route, e.handler
		}
	}

	return r, nil, nil
}

func (rt *Router) resolveTier(t int, k *requestKeys) *entry {
	if t == tierPath {
		return rt.resolvePath(k)
	}

	for _, e := range rt.tiers[t] {
		if e.matches(k) {
			return e
		}
	}

	return nil
}

// resolvePath tries the path routes whose first segment can match k, in
// rank order.
func (rt *Router) resolvePath(k *requestKeys) *entry {
	es := rt.tiers[tierPath]

	first := ""
	if len(k.segs) > 0 {
		first = k.segs[0]
	}

	// Walk the two ascending index lists together, so the routes are tried
	// in rank order.
	indexed, other := rt.pathIndex[first], rt.pathOther
	for len(indexed) > 0 || len(other) > 0 {
		var i int
		if len(other) == 0 || (len(indexed) > 0 && indexed[0] < other[0]) {
			i, indexed = indexed[0], indexed[1:]
		} else {
			i, other = other[0], other[1:]
		}

		if es[i].matches(k) {
			return es[i]
		}
	}

	return nil
}

// indexPaths indexes the sorted path tier by the first segment its patterns
// fix, and lists the routes that fix none.
func indexPaths(es []*entry) (index map[string][]int, other []int) {
	index = map[string][]int{}

	for i, e := range es {
		if first, ok := e.firstSegment(); ok {
			index[first] = append(index[first], i)
		} else {
			other = append(other, i)
		}
	}

	return index, other
}

// checkOverlap reports two routes of one keyed tier with identical keys and
// a common method. Owns and catch-all routes are ordered by declaration.
func checkOverlap(tiers *[tierCount][]*entry) error {
	for t := range tierOwns {
		seen := map[string][]*entry{}

		for _, e := range tiers[t] {
			key := e.route.Match.key()

			for _, prev := range seen[key] {
				if methodsIntersect(prev.route.Match.Methods, e.route.Match.Methods) {
					return fmt.Errorf("%w: %T (%s) and %T (%s) both declare %s", ErrRouteOverlap,
						prev.handler, prev.route.Service, e.handler, e.route.Service, e.route.Match.describe())
				}
			}

			seen[key] = append(seen[key], e)
		}
	}

	return nil
}

func newEntry(r *Route, h Handler, order int) (*entry, error) {
	tier, err := tierOf(r)
	if err != nil {
		return nil, err
	}

	e := &entry{route: *r, handler: h, tier: tier, order: order}

	if r.Match.Template != "" {
		if e.tmpl, err = parseTemplate(r.Match.Template); err != nil {
			return nil, err
		}

		e.hasTmpl = true
	}

	e.route.Match.Hosts = lowerAll(r.Match.Hosts)
	e.rank = rankOf(e)

	return e, nil
}

// tierOf validates r and returns its tier.
func tierOf(r *Route) (int, error) {
	if err := validRoute(r); err != nil {
		return 0, err
	}

	if r.Catchall {
		return tierCatchall, nil
	}

	if t, ok := keyTier(&r.Match); ok {
		return t, nil
	}

	if r.Owns != nil {
		return tierOwns, nil
	}

	return 0, fmt.Errorf("%w: %s route sets no key", ErrBadRoute, r.Service)
}

// keyTier is the tier of the most specific key m sets.
func keyTier(m *Match) (int, bool) {
	switch {
	case len(m.Hosts) > 0:
		return tierHosts, true
	case m.SigningName != "" || m.TargetPrefix != "" || m.QueryVersion != "":
		return tierSigning, true
	case m.ARM != nil:
		return tierARM, true
	case m.Template != "" || m.PathPrefix != "":
		return tierPath, true
	default:
		return 0, false
	}
}

// validRoute rejects a route that names no service or sets keys that cannot
// go together.
func validRoute(r *Route) error {
	m := &r.Match

	switch {
	case r.Service == "":
		return fmt.Errorf("%w: route %s names no service", ErrBadRoute, m.describe())
	case m.Template != "" && m.PathPrefix != "":
		return fmt.Errorf("%w: %s sets both a template and a path prefix", ErrBadRoute, r.Service)
	case m.ARM != nil && m.ARM.Namespace == "":
		return fmt.Errorf("%w: %s ARM type names no namespace", ErrBadRoute, r.Service)
	case r.Catchall && r.Owns == nil:
		return fmt.Errorf("%w: %s catch-all has no Owns", ErrBadRoute, r.Service)
	default:
		return nil
	}
}

// firstSegment returns the literal first path segment every request the
// route claims starts with, if there is one.
func (e *entry) firstSegment() (string, bool) {
	if e.hasTmpl {
		if len(e.tmpl) > 0 && e.tmpl[0].kind == segLiteral {
			return e.tmpl[0].lit, true
		}

		return "", false
	}

	// A prefix fixes the first segment only when that segment is complete.
	p, ok := strings.CutPrefix(e.route.Match.PathPrefix, "/")
	if !ok {
		return "", false
	}

	first, _, complete := strings.Cut(p, "/")

	return first, complete && first != ""
}

// matches reports whether every key of the route matches k.
func (e *entry) matches(k *requestKeys) bool {
	m := &e.route.Match

	if len(m.Methods) > 0 && !slices.Contains(m.Methods, k.r.Method) {
		return false
	}

	if len(m.Hosts) > 0 && !hostMatches(m.Hosts, k.host) {
		return false
	}

	if !e.awsKeysMatch(k) || !e.pathMatches(k) {
		return false
	}

	if len(m.Query) > 0 && !queryMatches(m.Query, k.query()) {
		return false
	}

	return e.route.Owns == nil || e.route.Owns(k.r)
}

func (e *entry) awsKeysMatch(k *requestKeys) bool {
	m := &e.route.Match

	if m.SigningName != "" && k.signingName() != m.SigningName {
		return false
	}

	if m.TargetPrefix != "" && !strings.HasPrefix(k.r.Header.Get("X-Amz-Target"), m.TargetPrefix) {
		return false
	}

	return m.QueryVersion == "" || formValue(k.r, "Version") == m.QueryVersion
}

func (e *entry) pathMatches(k *requestKeys) bool {
	m := &e.route.Match

	if m.ARM != nil && !armMatches(m.ARM, k.segs) {
		return false
	}

	if m.PathPrefix != "" && !strings.HasPrefix(k.r.URL.Path, m.PathPrefix) {
		return false
	}

	return !e.hasTmpl || e.tmpl.match(k.segs)
}

// requestKeys holds what routing reads from one request, each part computed
// at most once.
type requestKeys struct {
	r        *http.Request
	host     string
	segs     []string
	signing  string
	signed   bool
	q        url.Values
	queryErr bool
}

func newRequestKeys(r *http.Request) *requestKeys {
	return &requestKeys{r: r, host: hostOf(r), segs: splitPath(r.URL.Path)}
}

func (k *requestKeys) signingName() string {
	if !k.signed {
		k.signing, k.signed = sigv4.Service(k.r), true
	}

	return k.signing
}

func (k *requestKeys) query() url.Values {
	if k.q == nil && !k.queryErr {
		q, err := url.ParseQuery(k.r.URL.RawQuery)
		k.q, k.queryErr = q, err != nil
	}

	return k.q
}

// hostOf returns the request host without its port, in lower case.
func hostOf(r *http.Request) string {
	h := r.Host
	if h == "" {
		h = r.URL.Host
	}

	if strings.HasPrefix(h, "[") {
		if end := strings.IndexByte(h, ']'); end > 0 {
			return strings.ToLower(h[1:end])
		}
	}

	if i := strings.LastIndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}

	return strings.ToLower(h)
}

func hostMatches(patterns []string, host string) bool {
	for _, p := range patterns {
		if suffix, ok := strings.CutPrefix(p, "*"); ok {
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}

			continue
		}

		if host == p {
			return true
		}
	}

	return false
}

// formValue reads an AWS query parameter: from the parsed form when a
// normalizer filled it, else from the URL query, so routing never consumes
// the body.
func formValue(r *http.Request, key string) string {
	if r.Form != nil {
		return r.Form.Get(key)
	}

	return r.URL.Query().Get(key)
}

func queryMatches(want map[string]string, q url.Values) bool {
	for name, value := range want {
		got, ok := q[name]
		if !ok || (value != "" && !slices.Contains(got, value)) {
			return false
		}
	}

	return true
}

// armMatches compares the innermost /providers/{namespace}/{type} pair of
// the path with a.
func armMatches(a *ARMType, segs []string) bool {
	for i := len(segs) - 2; i >= 0; i-- {
		if !strings.EqualFold(segs[i], "providers") {
			continue
		}

		if !strings.EqualFold(segs[i+1], a.Namespace) {
			return false
		}

		return a.Type == "" || (i+2 < len(segs) && strings.EqualFold(segs[i+2], a.Type))
	}

	return false
}

func methodsIntersect(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}

	for _, m := range a {
		if slices.Contains(b, m) {
			return true
		}
	}

	return false
}

func lowerAll(ss []string) []string {
	if ss == nil {
		return nil
	}

	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.ToLower(s)
	}

	return out
}

// key is the identity of m's keys, without its methods, for the overlap
// check.
func (m *Match) key() string {
	hosts := lowerAll(m.Hosts)
	sort.Strings(hosts)

	query := make([]string, 0, len(m.Query))
	for name, value := range m.Query {
		query = append(query, name+"="+value)
	}

	sort.Strings(query)

	arm := ""
	if m.ARM != nil {
		arm = strings.ToLower(m.ARM.Namespace + "/" + m.ARM.Type)
	}

	return strings.Join([]string{
		strings.Join(hosts, ","), m.SigningName, m.TargetPrefix, m.QueryVersion,
		arm, m.PathPrefix, m.Template, strings.Join(query, "&"),
	}, "\x00")
}

// describe renders m's keys for error messages.
func (m *Match) describe() string {
	var parts []string

	add := func(name, value string) {
		if value != "" {
			parts = append(parts, name+"="+value)
		}
	}

	add("hosts", strings.Join(m.Hosts, ","))
	add("signing", m.SigningName)
	add("target", m.TargetPrefix)
	add("version", m.QueryVersion)

	if m.ARM != nil {
		add("arm", m.ARM.Namespace+"/"+m.ARM.Type)
	}

	add("prefix", m.PathPrefix)
	add("template", m.Template)
	add("methods", strings.Join(m.Methods, ","))

	return "{" + strings.Join(parts, " ") + "}"
}
