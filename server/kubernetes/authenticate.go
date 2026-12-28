package kubernetes

// The authenticate stage of the shared Kubernetes data plane. Under
// --enforce-auth a request to a cluster must carry a bearer token that cluster
// accepts: a token the cloud that created it verifies (EKS, GKE and AKS with
// Microsoft Entra integration, registered per distribution as that cloud's
// adapter), the token of the kubeconfig its
// control plane issued or one its OpenShift OAuth server minted (the others),
// or the admin token.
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
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// Verifier is a cloud's adapter: it reports whether token is a credential the
// cloud issued for cluster, such as the presigned STS URL `aws eks get-token`
// prints for an EKS cluster.
type Verifier func(r *http.Request, cluster k8sdriver.ClusterCredentials, token string) bool

// Verifiers holds each cloud's adapter by the distribution of the clusters the
// cloud creates. Every adapter is registered while the servers are built,
// before the gate serves; the gate only reads it.
type Verifiers struct {
	m map[k8sdriver.Distribution]Verifier
}

// Register sets the adapter for clusters of distribution d.
func (v *Verifiers) Register(d k8sdriver.Distribution, fn Verifier) {
	if v.m == nil {
		v.m = map[k8sdriver.Distribution]Verifier{}
	}

	v.m[d] = fn
}

func (v *Verifiers) get(d k8sdriver.Distribution) Verifier {
	if v == nil {
		return nil
	}

	return v.m[d]
}

// authenticator checks the callers of the clusters of one data plane.
type authenticator struct {
	api        API
	adminToken string
	verifiers  *Verifiers
}

func newAuthenticator(api API, a Access) *authenticator {
	return &authenticator{api: api, adminToken: a.AdminToken, verifiers: a.Verifiers}
}

// Scope implements server.Authenticator: a cluster token carries no limits of
// its own.
func (*authenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator. It lets the request through, or
// refuses it with the Kubernetes Status a real apiserver answers: 401
// Unauthorized for a token the cluster does not accept, and for an anonymous
// request 401 on EKS from Kubernetes 1.32 on (anonymous access is limited to
// the health endpoints there) and 403 Forbidden elsewhere, where
// system:anonymous may read only the health endpoints and /version. For an
// unknown cluster an anonymous request gets 401, and one with a token the data
// plane's 404.
func (a *authenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	token, present := bearerToken(r)

	if present && a.isAdmin(token) {
		return r.Context(), nil
	}

	uid, rest, ok := clusterPath(r.URL.Path)
	if !ok || uid == "" || !strings.HasPrefix(r.URL.Path, k8s.PathPrefix) {
		return nil, errUnauthorized()
	}

	cluster, known := a.api.Credentials(uid)

	switch {
	case !known:
		return r.Context(), unknownCluster(present)
	case publicPath(r.Method, rest, cluster):
		return r.Context(), nil
	case !present:
		return r.Context(), anonymous(r, rest, cluster)
	case a.accepts(r, uid, cluster, token):
		return r.Context(), nil
	}

	return nil, errUnauthorized()
}

// unknownCluster answers a request for a cluster that is gone. An anonymous one
// is refused as on any cluster: no path is open just because its cluster is
// gone. One with a token goes on to the 404 of the data plane.
func unknownCluster(present bool) error {
	if present {
		return nil
	}

	return errUnauthorized()
}

func errUnauthorized() error { return cerrors.New(cerrors.Unauthenticated, "Unauthorized") }

// isAdmin reports whether token is the serve admin token.
func (a *authenticator) isAdmin(token string) bool {
	return a.adminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(a.adminToken)) == 1
}

// accepts reports whether cluster uid takes token. An EKS or a GKE cluster has
// no static token: it takes only what its cloud's adapter verifies. An AKS
// cluster with Microsoft Entra integration takes that too, and has its static
// token as long as it has local accounts. The others
// take the token of the kubeconfig their control plane issued and one their
// OpenShift OAuth server minted.
func (a *authenticator) accepts(r *http.Request, uid string, cluster k8sdriver.ClusterCredentials, token string) bool {
	switch cluster.Distribution {
	case k8sdriver.DistributionEKS, k8sdriver.DistributionGKE:
		verify := a.verifiers.get(cluster.Distribution)

		return verify != nil && verify(r, cluster, token)
	case k8sdriver.DistributionAKS:
		if cluster.SignIn.Entra {
			if verify := a.verifiers.get(cluster.Distribution); verify != nil && verify(r, cluster, token) {
				return true
			}
		}

		if cluster.SignIn.NoLocalAccounts {
			return false
		}
	case k8sdriver.DistributionUpstream:
	}

	return a.api.VerifyToken(uid, token)
}

// eksAnonymousMinor is the Kubernetes minor from which an EKS cluster refuses
// anonymous requests to anything but the health endpoints.
const eksAnonymousMinor = 32

// anonymous answers a request without credentials for a path that is not
// public: nil when the request may go on.
func anonymous(r *http.Request, rest string, cluster k8sdriver.ClusterCredentials) error {
	if cluster.Distribution == k8sdriver.DistributionEKS && cluster.Minor >= eksAnonymousMinor {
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
func publicPath(method, rest string, cluster k8sdriver.ClusterCredentials) bool {
	if isRead(method) && isHealthPath(rest) {
		return true
	}

	return cluster.Flavor == k8sdriver.FlavorOpenShift && isOAuthPath(rest)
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
