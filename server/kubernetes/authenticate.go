package kubernetes

// The authenticate stage of the shared Kubernetes data plane. Under
// --enforce-auth a request to a cluster must carry a bearer token that cluster
// accepts: the token of the kubeconfig its control plane issued, a token its
// OpenShift OAuth server minted, a token the cloud that created it verifies
// (registered per distribution as that cloud's adapter), or the admin token.
// Health endpoints stay open.

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
)

// Verifier is a cloud's adapter: it reports whether token is a credential the
// cloud issued for cluster, such as the presigned STS URL `aws eks get-token`
// prints for an EKS cluster.
type Verifier func(r *http.Request, cluster k8s.ClusterCredentials, token string) bool

// Verifiers holds each cloud's adapter by the distribution of the clusters the
// cloud creates. Every adapter is registered while the servers are built,
// before the gate serves; the gate only reads it.
type Verifiers struct {
	m map[k8s.Distribution]Verifier
}

// Register sets the adapter for clusters of distribution d.
func (v *Verifiers) Register(d k8s.Distribution, fn Verifier) {
	if v.m == nil {
		v.m = map[k8s.Distribution]Verifier{}
	}

	v.m[d] = fn
}

func (v *Verifiers) get(d k8s.Distribution) Verifier {
	if v == nil {
		return nil
	}

	return v.m[d]
}

// Gate authenticates requests to the clusters of one data plane.
type Gate struct {
	api        *k8s.APIServer
	adminToken string
	verifiers  *Verifiers
}

// NewGate builds the stage for api. adminToken may be empty.
func NewGate(api *k8s.APIServer, adminToken string, verifiers *Verifiers) *Gate {
	return &Gate{api: api, adminToken: adminToken, verifiers: verifiers}
}

// Server returns the data plane behind the stage, for the Kubernetes listener.
// Paths outside /k8s/ reach the data plane too, which answers them itself.
func (g *Gate) Server() *server.Server {
	return server.MustNew(newGates(g), NewListener(g.api))
}

// Scope implements server.Authenticator: a cluster token carries no limits of
// its own.
func (*Gate) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator. It lets the request through, or
// refuses it with the Kubernetes Status a real apiserver answers: 401
// Unauthorized for a token the cluster does not accept, and for an anonymous
// request 401 on EKS (anonymous access is limited to health endpoints there)
// and 403 Forbidden elsewhere, where system:anonymous may read only the health
// endpoints and /version. For an unknown cluster an anonymous request gets
// 401, and one with a token the data plane's 404.
func (g *Gate) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	token, present := bearerToken(r)

	if present && g.isAdmin(token) {
		return r.Context(), nil
	}

	uid, rest, ok := clusterPath(r.URL.Path)
	if !ok || uid == "" || !strings.HasPrefix(r.URL.Path, k8s.PathPrefix) {
		return nil, errUnauthorized()
	}

	cluster, known := g.api.Credentials(uid)

	switch {
	case !known && !present:
		// Refused as on any cluster: no path is open just because its cluster is gone.
		return nil, errUnauthorized()
	case !known, publicPath(r.Method, rest, cluster):
		// An unknown cluster is answered 404 by the data plane.
		return r.Context(), nil
	case !present:
		return r.Context(), anonymous(r, rest, cluster)
	}

	if g.accepts(r, uid, cluster, token) {
		return r.Context(), nil
	}

	return nil, errUnauthorized()
}

func errUnauthorized() error { return cerrors.New(cerrors.Unauthenticated, "Unauthorized") }

// isAdmin reports whether token is the serve admin token.
func (g *Gate) isAdmin(token string) bool {
	return g.adminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(g.adminToken)) == 1
}

// accepts reports whether cluster uid takes token: the token its kubeconfig
// carries, one its OpenShift OAuth server minted, or one its cloud's adapter
// verifies.
func (g *Gate) accepts(r *http.Request, uid string, cluster k8s.ClusterCredentials, token string) bool {
	if g.api.VerifyToken(uid, token) {
		return true
	}

	verify := g.verifiers.get(cluster.Distribution)

	return verify != nil && verify(r, cluster, token)
}

// anonymous answers a request without credentials for a path that is not
// public: nil when the request may go on.
func anonymous(r *http.Request, rest string, cluster k8s.ClusterCredentials) error {
	if cluster.Distribution == k8s.DistributionEKS {
		return errUnauthorized()
	}

	if isRead(r.Method) && strings.TrimSuffix(rest, "/") == versionPath {
		return nil
	}

	return statusError(anonymousForbidden(r, rest))
}

// statusError is the cloudemu error of a 403 the apiserver packages build. It
// keeps the status details, so the client reads the resource it named.
func statusError(err *apierrors.StatusError) error {
	return cerrors.New(cerrors.PermissionDenied, err.ErrStatus.Message).WithDetails(*err.ErrStatus.Details)
}

// anonymousUser is the user an apiserver gives a request without credentials.
const anonymousUser = "system:anonymous"

// forbiddenReason is the authorizer's reason a Forbidden status quotes.
type forbiddenReason string

func (f forbiddenReason) Error() string { return string(f) }

// anonymousForbidden is the 403 an apiserver's authorizer answers
// system:anonymous with: it names the verb and the resource, its API group and
// namespace, or the path of a non-resource request.
func anonymousForbidden(r *http.Request, rest string) *apierrors.StatusError {
	route := parseRoute(rest)
	if route == nil {
		return apierrors.NewForbidden(schema.GroupResource{}, "",
			forbiddenReason(fmt.Sprintf("User %q cannot %s path %q", anonymousUser, strings.ToLower(r.Method), rest)))
	}

	resource := route.Resource
	if route.Subresource != "" {
		resource += "/" + route.Subresource
	}

	// A namespace is its own namespace, as the apiserver's request info has it.
	ns := route.Namespace
	if ns == "" && route.Resource == "namespaces" {
		ns = route.Name
	}

	scope := "at the cluster scope"
	if ns != "" {
		scope = fmt.Sprintf("in the namespace %q", ns)
	}

	reason := forbiddenReason(fmt.Sprintf("User %q cannot %s resource %q in API group %q %s",
		anonymousUser, resourceVerb(r, route.Name), resource, route.APIGroup, scope))

	return apierrors.NewForbidden(schema.GroupResource{Group: route.APIGroup, Resource: route.Resource}, route.Name, reason)
}

// resourceVerb is the authorizer verb of a resource request: a read without a
// name is a list, or a watch with ?watch, and a delete without one is a
// deletecollection.
func resourceVerb(r *http.Request, name string) string {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if name != "" {
			return "get"
		}

		if watch, _ := strconv.ParseBool(r.URL.Query().Get("watch")); watch {
			return "watch"
		}

		return "list"
	case http.MethodPost:
		return "create"
	case http.MethodPut:
		return "update"
	case http.MethodPatch:
		return "patch"
	case http.MethodDelete:
		if name == "" {
			return "deletecollection"
		}

		return "delete"
	default:
		return strings.ToLower(r.Method)
	}
}

// publicPath reports whether a cluster serves rest to anyone: the health
// endpoints, and on OpenShift the OAuth server a client signs in at.
func publicPath(method, rest string, cluster k8s.ClusterCredentials) bool {
	if isRead(method) && isHealthPath(rest) {
		return true
	}

	return cluster.Flavor == k8s.FlavorOpenShift && isOAuthPath(rest)
}

// bearerToken returns the token of an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) (string, bool) {
	const prefix = "bearer "

	h := r.Header.Get("Authorization")
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}

	token := strings.TrimSpace(h[len(prefix):])

	return token, token != ""
}

func isRead(method string) bool { return method == http.MethodGet || method == http.MethodHead }
