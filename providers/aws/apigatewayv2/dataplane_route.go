package apigatewayv2

import (
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	anyMethod      = "ANY"
	defaultRouteID = "$default"
)

// Segment kinds, ordered by specificity.
const (
	segParam   = 1
	segLiteral = 2
)

// Route classes, ordered by priority: a full match beats a greedy-variable match,
// which beats the $default route.
const (
	classDefault = iota
	classGreedy
	classFull
)

// routeMatch is a candidate route for a request.
type routeMatch struct {
	route    *driver.Route
	class    int
	prefix   int   // greedy: number of leading segments before the {proxy+} variable
	kinds    []int // per leading segment: segLiteral or segParam
	explicit bool  // the route names the request method rather than ANY
	params   map[string]string
}

// better reports whether m outranks o.
func (m *routeMatch) better(o *routeMatch) bool {
	if m.class != o.class {
		return m.class > o.class
	}

	if m.class == classGreedy && m.prefix != o.prefix {
		return m.prefix > o.prefix
	}

	for i := 0; i < len(m.kinds) && i < len(o.kinds); i++ {
		if m.kinds[i] != o.kinds[i] {
			return m.kinds[i] > o.kinds[i]
		}
	}

	return m.explicit && !o.explicit
}

// splitRouteKey splits "GET /pets/{id}" into its method and path. $default has
// neither.
func splitRouteKey(key string) (method, path string, ok bool) {
	if key == defaultRouteID {
		return "", "", false
	}

	method, path, ok = strings.Cut(key, " ")
	if !ok {
		return "", "", false
	}

	return method, strings.TrimSpace(path), true
}

// pathSegments splits a request or route path into segments; "/pets/" keeps its
// empty trailing segment so it does not match "/pets".
func pathSegments(p string) []string {
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// matchPath matches a route's path template against the request segments.
func matchPath(tmpl, req []string) (m routeMatch, ok bool) {
	m.params = map[string]string{}
	m.class = classFull

	for i, t := range tmpl {
		name, isVar := variableName(t)

		if isVar && strings.HasSuffix(name, "+") {
			return matchGreedy(m, tmpl, req, i, strings.TrimSuffix(name, "+"))
		}

		if i >= len(req) || !matchSegment(&m, t, name, isVar, req[i]) {
			return m, false
		}
	}

	return m, len(tmpl) == len(req)
}

// matchGreedy completes a match at a {name+} segment, which must be last and
// capture at least one non-empty trailing segment.
func matchGreedy(m routeMatch, tmpl, req []string, at int, name string) (routeMatch, bool) {
	rest := joinRest(req[min(at, len(req)):])
	if at != len(tmpl)-1 || len(req) <= at || rest == "" {
		return m, false
	}

	m.class, m.prefix = classGreedy, at
	m.params[name] = unescape(rest)

	return m, true
}

// matchSegment matches one non-greedy template segment, recording its kind and
// any captured parameter.
func matchSegment(m *routeMatch, tmplSeg, varName string, isVar bool, reqSeg string) bool {
	switch {
	case isVar:
		if reqSeg == "" {
			return false
		}

		m.params[varName] = unescape(reqSeg)
		m.kinds = append(m.kinds, segParam)
	case tmplSeg == reqSeg:
		m.kinds = append(m.kinds, segLiteral)
	default:
		return false
	}

	return true
}

func variableName(seg string) (string, bool) {
	if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
		return seg[1 : len(seg)-1], true
	}

	return "", false
}

func joinRest(segs []string) string { return strings.Join(segs, "/") }

func unescape(s string) string {
	if v, err := url.PathUnescape(s); err == nil {
		return v
	}

	return s
}

// selectRoute picks the most specific route for the request: a full match for
// the route and method, then a greedy-variable match, then $default. ok is false
// when nothing matches.
func selectRoute(routes map[string]*driver.Route, method, path string) (routeMatch, bool) {
	req := pathSegments(path)

	var best routeMatch

	found := false

	for _, rt := range routes {
		m, ok := candidate(rt, method, req)
		if !ok {
			continue
		}

		if !found || m.better(&best) {
			best, found = m, true
		}
	}

	return best, found
}

func candidate(rt *driver.Route, method string, req []string) (routeMatch, bool) {
	rm, rpath, ok := splitRouteKey(rt.RouteKey)
	if !ok {
		return routeMatch{route: rt, class: classDefault}, rt.RouteKey == defaultRouteID
	}

	if rm != anyMethod && rm != method {
		return routeMatch{}, false
	}

	m, ok := matchPath(pathSegments(rpath), req)
	if !ok {
		return routeMatch{}, false
	}

	m.route = rt
	m.explicit = rm != anyMethod

	return m, true
}
