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
// strongest key it sets. A gRPC call sees only the gRPC tier, and an HTTP
// request every other one.
const (
	tierMount    = iota // Route.Mount, before the normalizers run
	tierGRPC            // Match.GRPCService
	tierHosts           // Match.Hosts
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
	// declared holds every route, in declared order.
	declared    []*entry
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
	// armTypes are the segments of Match.ARM.Type, outermost first.
	armTypes []string
	rank     rank
	order    int
	// members are the routes of the group this entry leads, in declared
	// order, itself first. Only the lead sits in a tier.
	members []*entry
}

// NewRouter builds a router from the routes of hs, in that order. Every
// handler must declare at least one route. ns run once, in order, before each
// Resolve.
func NewRouter(hs []Handler, ns ...Normalizer) (*Router, error) {
	var (
		tiers    [tierCount][]*entry
		declared []*entry
	)

	groups := map[string]*entry{}

	for _, h := range hs {
		routes := h.Routes()
		if len(routes) == 0 {
			return nil, fmt.Errorf("%w: %T declares no routes", ErrBadRoute, h)
		}

		for i := range routes {
			e, err := newEntry(&routes[i], h, len(declared))
			if err != nil {
				return nil, fmt.Errorf("%T: %w", h, err)
			}

			declared = append(declared, e)

			if err = place(&tiers, groups, e); err != nil {
				return nil, fmt.Errorf("%T: %w", h, err)
			}
		}
	}

	for _, es := range tiers {
		sort.SliceStable(es, func(i, j int) bool { return es[i].rank.before(&es[j].rank) })
	}

	if err := checkOverlap(&tiers); err != nil {
		return nil, err
	}

	index, other := indexPaths(tiers[tierPath])

	return &Router{tiers: tiers, normalizers: ns, pathIndex: index, pathOther: other, declared: declared}, nil
}

// Resolve runs the normalizers and returns the request they produced, the
// route that claims it and that route's handler. Both are nil when no route
// claims the request.
func (rt *Router) Resolve(r *http.Request) (*http.Request, *Route, Handler) {
	if m := rt.mountOf(r); m != nil {
		return m.Resolve(r)
	}

	r = rt.normalize(r)
	route, h, _ := rt.pick(r)

	return r, route, h
}

// normalize runs the normalizers on r, in order.
func (rt *Router) normalize(r *http.Request) *http.Request {
	for _, n := range rt.normalizers {
		r = n(r)
	}

	return r
}

// pick returns the route that claims a normalized request, and its handler.
// probed reports that the choice read stored state: a member of a group was
// asked, so the answer may differ once the scope is known.
func (rt *Router) pick(r *http.Request) (route *Route, h Handler, probed bool) {
	k := newRequestKeys(r)

	if _, ok := GRPCCallOf(r); ok {
		if e := rt.resolveTier(tierGRPC, k); e != nil {
			return &e.route, e.handler, k.probed
		}

		return nil, nil, k.probed
	}

	for t := tierGRPC + 1; t < tierCount; t++ {
		if e := rt.resolveTier(t, k); e != nil {
			return &e.route, e.handler, k.probed
		}
	}

	return nil, nil, k.probed
}

func (rt *Router) resolveTier(t int, k *requestKeys) *entry {
	if t == tierPath {
		return rt.resolvePath(k)
	}

	for _, e := range rt.tiers[t] {
		if claimed := e.claim(k); claimed != nil {
			return claimed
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

		if claimed := es[i].claim(k); claimed != nil {
			return claimed
		}
	}

	return nil
}

// place puts e in its tier, or adds it to the group it joins: only the lead
// of a group sits in a tier.
func place(tiers *[tierCount][]*entry, groups map[string]*entry, e *entry) error {
	g := e.route.Group
	if lead, ok := groups[g]; ok {
		return lead.addMember(e)
	}

	if g != "" {
		e.members = []*entry{e}
		groups[g] = e
	}

	tiers[e.tier] = append(tiers[e.tier], e)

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

	if r.Match.ARM != nil && r.Match.ARM.Type != "" {
		e.armTypes = strings.Split(r.Match.ARM.Type, "/")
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

	if r.Mount != nil {
		return tierMount, nil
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
	case m.GRPCService != "":
		return tierGRPC, true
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
	case r.Mount != nil && !r.mountsPath():
		return fmt.Errorf("%w: %s mount %s takes a path prefix or a template and nothing else", ErrBadRoute, r.Service, m.describe())
	case m.GRPCService != "" && m.key() != (&Match{GRPCService: m.GRPCService}).key():
		return fmt.Errorf("%w: %s names a gRPC service and other keys", ErrBadRoute, r.Service)
	case m.ARM != nil:
		if err := validARMType(r.Service, m.ARM); err != nil {
			return err
		}
	}

	return validOwner(r)
}

// validOwner rejects a catch-all or a probe that lacks the field it works with.
func validOwner(r *Route) error {
	switch {
	case r.Catchall && r.Owns == nil:
		return fmt.Errorf("%w: %s catch-all has no Owns", ErrBadRoute, r.Service)
	case r.Probe != nil && r.Group == "":
		return fmt.Errorf("%w: %s route has a probe but no group", ErrBadRoute, r.Service)
	default:
		return nil
	}
}

// validARMType rejects an ARM key without a namespace or with an empty type
// segment.
func validARMType(service string, a *ARMType) error {
	if a.Namespace == "" {
		return fmt.Errorf("%w: %s ARM type names no namespace", ErrBadRoute, service)
	}

	if a.Type != "" && slices.Contains(strings.Split(a.Type, "/"), "") {
		return fmt.Errorf("%w: %s ARM type %q has an empty segment", ErrBadRoute, service, a.Type)
	}

	return nil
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

// addMember adds m to the group e leads. Every member declares the lead's
// keys.
func (e *entry) addMember(m *entry) error {
	if m.tier != e.tier || m.route.Match.key() != e.route.Match.key() ||
		!slices.Equal(m.route.Match.Methods, e.route.Match.Methods) {
		return fmt.Errorf("%w: %s route %s does not declare the keys of group %s, %s", ErrBadRoute,
			m.route.Service, m.route.Match.describe(), e.route.Group, e.route.Match.describe())
	}

	e.members = append(e.members, m)

	return nil
}

// claim returns the entry that serves k when the route's keys match it: the
// route itself, or for a group the first member that accepts the request.
// It returns nil when the route does not claim k.
func (e *entry) claim(k *requestKeys) *entry {
	if !e.keysMatch(k) {
		return nil
	}

	if e.members == nil {
		if e.route.Owns == nil || e.route.Owns(k.r) {
			return e
		}

		return nil
	}

	for _, m := range e.members {
		if (m.route.Owns == nil || m.route.Owns(k.r)) && m.probe(k) {
			return m
		}
	}

	return nil
}

// probe asks the route's Probe about the request.
func (e *entry) probe(k *requestKeys) bool {
	if e.route.Probe == nil {
		return true
	}

	k.probed = true

	return e.route.Probe(k.r)
}

// keysMatch reports whether every key of the route matches k.
func (e *entry) keysMatch(k *requestKeys) bool {
	m := &e.route.Match

	if m.GRPCService != "" {
		c, _ := GRPCCallOf(k.r)

		return c.Service == m.GRPCService
	}

	if len(m.Methods) > 0 && !slices.Contains(m.Methods, k.r.Method) {
		return false
	}

	if len(m.Hosts) > 0 && !hostMatches(m.Hosts, k.host) {
		return false
	}

	if !e.awsKeysMatch(k) || !e.pathMatches(k) {
		return false
	}

	return len(m.Query) == 0 || queryMatches(m.Query, k.query())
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

	if m.ARM != nil && !armMatches(m.ARM.Namespace, e.armTypes, k.segs) {
		return false
	}

	if m.PathPrefix != "" && !strings.HasPrefix(k.r.URL.Path, m.PathPrefix) {
		return false
	}

	return !e.hasTmpl || e.tmpl.match(k.segs) || (k.escSegs != nil && e.tmpl.match(k.escSegs))
}

// requestKeys holds what routing reads from one request, each part computed
// at most once.
type requestKeys struct {
	r        *http.Request
	host     string
	segs     []string
	escSegs  []string // segs with an escaped slash kept inside its segment; nil without one
	signing  string
	signed   bool
	q        url.Values
	queryErr bool
	probed   bool // a Probe was asked
}

func newRequestKeys(r *http.Request) *requestKeys {
	return &requestKeys{r: r, host: hostOf(r), segs: splitPath(r.URL.Path), escSegs: escapedSegments(r.URL)}
}

// escapedSegments returns the unescaped segments of a path that holds an
// escaped slash: an ARN or an S3 URI as one path parameter. It returns nil for
// any other path.
func escapedSegments(u *url.URL) []string {
	if !strings.Contains(strings.ToLower(u.RawPath), "%2f") {
		return nil
	}

	segs := splitPath(u.RawPath)
	for i, s := range segs {
		seg, err := url.PathUnescape(s)
		if err != nil {
			return nil
		}

		segs[i] = seg
	}

	return segs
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
		if globMatch(p, host) {
			return true
		}
	}

	return false
}

// globMatch reports whether s fits pattern p, in which each * matches one or
// more characters.
func globMatch(p, s string) bool {
	lit, rest, wild := strings.Cut(p, "*")
	if !wild {
		return p == s
	}

	tail, ok := strings.CutPrefix(s, lit)
	if !ok {
		return false
	}

	for i := 1; i <= len(tail); i++ {
		if globMatch(rest, tail[i:]) {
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
// the path with namespace and types: each type segment follows the name of
// the one before it.
func armMatches(namespace string, types, segs []string) bool {
	// Azure counts an empty segment such as the double slash in
	// .../providers/Microsoft.Compute//availabilitySets/x as one separator, so
	// empty segments do not take part in the type names.
	segs = slices.DeleteFunc(slices.Clone(segs), func(s string) bool { return s == "" })

	for i := len(segs) - 2; i >= 0; i-- {
		if !strings.EqualFold(segs[i], "providers") {
			continue
		}

		if !strings.EqualFold(segs[i+1], namespace) {
			return false
		}

		at := i + 2
		for _, t := range types {
			if at >= len(segs) || !strings.EqualFold(segs[at], t) {
				return false
			}

			at += 2
		}

		return true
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
		arm, m.PathPrefix, m.Template, strings.Join(query, "&"), m.GRPCService,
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

	add("grpc", m.GRPCService)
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
