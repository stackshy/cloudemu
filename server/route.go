package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// Route declares one family of requests a Handler serves. A route matches a
// request when every key it sets matches; a key left empty matches anything.
// The keys a route sets also pick its tier in the router (see NewRouter).
type Route struct {
	// Service names the API the route belongs to: the AWS signing name, the
	// ARM namespace, the Google API, the OCI service, "kubernetes" or "ocm".
	Service string
	Match   Match
	// Owns is a predicate over the request alone, never over stored state. On a
	// route with no Match key it is the route's only test; on a route with keys
	// it narrows them, for a shape a template cannot spell.
	Owns func(*http.Request) bool
	// Catchall routes are consulted after every other route. They need Owns.
	Catchall bool
	// Operation is the operation a REST route serves, when the route alone
	// names it.
	Operation string
	// Group joins routes of several handlers that declare the same keys and
	// tell their requests apart by stored state, which a request alone cannot
	// show. The router tries the members in declared order; the first whose
	// Owns and Probe accept the request serves it, and when none does,
	// routing goes on past the group. Groups are the only routes that read
	// stored state.
	Group string
	// Probe reports, reading stored state, whether this member of Group
	// serves the request. A member without Probe serves every request its
	// keys and Owns accept, so it is the group's fallback.
	Probe func(*http.Request) bool
	// DataPlane names the scope.DataPlaneKind that finds the parent resource
	// of the route's requests. Empty for a route whose path names it.
	DataPlane string
	// Codec writes the errors raised before the handler runs, such as a missing
	// signature, in the protocol the route's clients read.
	Codec Codec
	// Public reports whether the route serves the request without credentials,
	// as AWS does for its noAuth operations. Nil means it always needs them. It
	// must be true only for the exact requests the handler itself serves
	// publicly, and decide from the method, URL and headers alone: the body is
	// authorized later.
	Public func(*http.Request) bool
	// Locks says whether Azure management locks hold for the route.
	Locks LockRule
	// Auth is the scheme the callers of the route authenticate with. Empty
	// uses Gates.DefaultAuth.
	Auth AuthScheme
	// APIVersion says which api-version an Azure route asks for.
	APIVersion APIVersionRule
	// Mount hands the requests under Match.PathPrefix or Match.Template to another server. They
	// go through that server's stages, and through none of this one: neither
	// its normalizers nor its gates see them. See Mounted.
	Mount *Server
}

// APIVersionRule says what the api-version query parameter of a request must
// look like.
type APIVersionRule uint8

const (
	// APIVersionUnchecked asks for none.
	APIVersionUnchecked APIVersionRule = iota
	// APIVersionDated asks for a date with an optional preview suffix, as every
	// Azure Resource Manager path does.
	APIVersionDated
	// APIVersionPresent asks for any value, as the Key Vault data plane does.
	APIVersionPresent
	// APIVersionDatedOptional allows an omitted api-version and validates one
	// like APIVersionDated when it is supplied.
	APIVersionDatedOptional
)

// LockRule says whether a management lock can block a request.
type LockRule uint8

const (
	// LockEnforced blocks what a lock covers.
	LockEnforced LockRule = iota
	// LockExempt ignores locks. The locks API needs it, or a locked scope could
	// never be unlocked.
	LockExempt
)

// Always is the Public of a route that never needs credentials.
func Always(*http.Request) bool { return true }

// WithCodec gives c to each of routes that names no codec, and returns routes.
func WithCodec(c Codec, routes []Route) []Route {
	for i := range routes {
		if routes[i].Codec == nil {
			routes[i].Codec = c
		}
	}

	return routes
}

// Match holds the request keys a route matches on.
type Match struct {
	// Hosts are exact hosts or patterns in which each * matches one or more
	// characters ("*.blob.core.windows.net", "*.execute-api.*"), compared
	// without the port and case-insensitively.
	Hosts []string
	// SigningName is the service of the request's AWS SigV4 credential scope,
	// from the Authorization header or a presigned query.
	SigningName string
	// TargetPrefix is a prefix of the X-Amz-Target header.
	TargetPrefix string
	// QueryVersion is the Version parameter of an AWS query request, read
	// from r.Form when it is parsed and from the URL query otherwise.
	QueryVersion string
	// PathPrefix is a plain string prefix of the URL path.
	PathPrefix string
	// Template is a path pattern. Literal segments match themselves, {name}
	// matches one non-empty segment, a trailing {name?} matches zero or one,
	// and ** matches any number of segments. Leading and trailing slashes of
	// the request path are ignored.
	Template string
	// ARM is the innermost /providers/{namespace}/{type} pair of an Azure
	// Resource Manager path.
	ARM *ARMType
	// GRPCService is the full name of a gRPC service. The route takes the calls
	// of that service and no HTTP request (see GRPCCall).
	GRPCService string
	// Methods are the HTTP methods the route serves; empty serves every method.
	Methods []string
	// Query lists URL query parameters the request must carry. An empty value
	// asks only that the parameter is present.
	Query map[string]string
}

// ARMType is a resource provider namespace and resource type. An empty Type
// matches every type of the namespace. A nested type is written as ARM writes
// it, "databaseAccounts/sqlDatabases", and matches the type segments that
// alternate with resource names: .../databaseAccounts/{name}/sqlDatabases.
// Both compare case-insensitively, as ARM does.
type ARMType struct {
	Namespace string
	Type      string
}

// ARMRoutes declares one route per resource type of an Azure Resource Manager
// namespace, each narrowed by owns, with ARM's errors and api-version. A type may be nested
// (see ARMType).
func ARMRoutes(namespace string, owns func(*http.Request) bool, types ...string) []Route {
	routes := make([]Route, 0, len(types))

	for _, t := range types {
		routes = append(routes, Route{
			Service: namespace, Match: Match{ARM: &ARMType{Namespace: namespace, Type: t}}, Owns: owns, Codec: azurearm.ARM,
			APIVersion: APIVersionDated,
		})
	}

	return routes
}

// segKind is the kind of one template segment.
type segKind uint8

const (
	segLiteral  segKind = iota // matches itself
	segVar                     // {name}: one non-empty segment
	segOptional                // {name?}: zero or one non-empty segment, trailing only
	segRest                    // **: any number of segments
)

type templateSeg struct {
	kind segKind
	lit  string
}

// template is a parsed Match.Template.
type template []templateSeg

func parseTemplate(s string) (template, error) {
	if !strings.HasPrefix(s, "/") {
		return nil, fmt.Errorf("%w: template %q does not start with /", ErrBadRoute, s)
	}

	t := template{}
	trimmed := strings.Trim(s, "/")

	if trimmed == "" {
		return t, nil
	}

	for _, part := range strings.Split(trimmed, "/") {
		seg, err := parseTemplateSeg(s, part)
		if err != nil {
			return nil, err
		}

		t = append(t, seg)
	}

	return t, t.check(s)
}

// check rejects a fixed segment after an optional one, and a template that
// mixes optional segments and **.
func (t template) check(s string) error {
	var optional, rest bool

	for _, seg := range t {
		if optional && seg.kind != segOptional {
			return fmt.Errorf("%w: template %q has a segment after an optional one", ErrBadRoute, s)
		}

		optional = optional || seg.kind == segOptional
		rest = rest || seg.kind == segRest
	}

	if optional && rest {
		return fmt.Errorf("%w: template %q mixes optional segments and **", ErrBadRoute, s)
	}

	return nil
}

func parseTemplateSeg(tmpl, part string) (templateSeg, error) {
	switch {
	case part == "**":
		return templateSeg{kind: segRest}, nil
	case strings.HasPrefix(part, "{") && strings.HasSuffix(part, "?}") && len(part) > len("{?}"):
		return templateSeg{kind: segOptional}, nil
	case strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") && len(part) > len("{}"):
		return templateSeg{kind: segVar}, nil
	case part == "" || strings.ContainsAny(part, "{}*?"):
		return templateSeg{}, fmt.Errorf("%w: template %q has a bad segment %q", ErrBadRoute, tmpl, part)
	default:
		return templateSeg{kind: segLiteral, lit: part}, nil
	}
}

// match reports whether the path segments segs fit t.
func (t template) match(segs []string) bool {
	for i, ts := range t {
		switch ts.kind {
		case segRest:
			return t[i+1:].matchAfterRest(segs)
		case segOptional:
			// Every segment left in t is optional.
			return len(segs) <= len(t)-i && !slices.Contains(segs, "")
		case segVar, segLiteral:
			if !ts.fits(segs) {
				return false
			}
		}

		segs = segs[1:]
	}

	return len(segs) == 0
}

// matchAfterRest reports whether t fits segs once ** has taken any number
// of leading segments.
func (t template) matchAfterRest(segs []string) bool {
	for skip := 0; skip <= len(segs); skip++ {
		if t.match(segs[skip:]) {
			return true
		}
	}

	return false
}

// fits reports whether a variable or literal segment takes the first of segs.
func (ts templateSeg) fits(segs []string) bool {
	if len(segs) == 0 || segs[0] == "" {
		return false
	}

	return ts.kind == segVar || segs[0] == ts.lit
}

// splitPath returns the segments of a URL path without its leading and
// trailing slashes.
func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}

	return strings.Split(p, "/")
}

// rank orders the routes of one tier, most specific first. Each field is
// compared in turn, larger first.
type rank [rankFields]int

const (
	rankHost    = iota // exact host over wildcard; longer over shorter
	rankTarget         // longer X-Amz-Target prefix
	rankSigning        // a signing name is set
	rankVersion        // a query version is set
	rankARM            // nested type over type over namespace alone
	rankLiteral        // longer literal path start
	rankExact          // fixed path over {var} over {var?} over ** or a prefix
	rankQuery          // more query parameters
	rankMethods        // methods are listed
	rankOwns           // Owns narrows the keys
	rankFields
)

// exactHost puts any exact host ahead of every wildcard.
const exactHost = 1 << 16

func rankOf(e *entry) rank {
	m := &e.route.Match

	var rk rank

	for _, h := range m.Hosts {
		score := len(h)
		if !strings.Contains(h, "*") {
			score += exactHost
		}

		rk[rankHost] = max(rk[rankHost], score)
	}

	rk[rankTarget] = len(m.TargetPrefix)
	rk[rankSigning] = boolRank(m.SigningName != "")
	rk[rankVersion] = boolRank(m.QueryVersion != "")

	if m.ARM != nil {
		rk[rankARM] = 1 + len(e.armTypes)
	}

	rk[rankLiteral], rk[rankExact] = pathRank(e)
	rk[rankQuery] = len(m.Query)
	rk[rankMethods] = boolRank(len(m.Methods) > 0)
	rk[rankOwns] = boolRank(e.route.Owns != nil)

	return rk
}

// Path exactness, best first.
const (
	exactNone = iota // a prefix, **, or no path key
	exactOptional
	exactVar
	exactFixed
)

// pathRank returns the length of the literal start of the route's path key
// and how exact the key is.
func pathRank(e *entry) (literal, exact int) {
	if !e.hasTmpl {
		return len(e.route.Match.PathPrefix), exactNone
	}

	exact = exactFixed
	counting := true

	for _, ts := range e.tmpl {
		switch ts.kind {
		case segLiteral:
			if counting {
				literal += len(ts.lit) + 1
			}

			continue
		case segVar:
			exact = min(exact, exactVar)
		case segOptional:
			exact = min(exact, exactOptional)
		case segRest:
			exact = exactNone
		}

		counting = false
	}

	return literal, exact
}

func boolRank(b bool) int {
	if b {
		return 1
	}

	return 0
}

// before reports whether rk sorts ahead of other.
func (rk *rank) before(other *rank) bool {
	for i := range rk {
		if rk[i] != other[i] {
			return rk[i] > other[i]
		}
	}

	return false
}
