// Package kubernetes is the authenticate stage of the shared Kubernetes data
// plane. Under --enforce-auth a request to a cluster must carry a bearer token
// that cluster accepts: the token of the kubeconfig its control plane issued,
// a token its OpenShift OAuth server minted, a token the cloud that created it
// verifies (registered per distribution as that cloud's adapter), or the admin
// token. Health endpoints stay open.
package kubernetes

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
)

// clusterPrefix roots every cluster's API: /k8s/<uid>/...
const clusterPrefix = "/k8s/"

// Verifier is a cloud's adapter: it reports whether token is a credential the
// cloud issued for cluster, such as the presigned STS URL `aws eks get-token`
// prints for an EKS cluster.
type Verifier func(r *http.Request, cluster k8s.ClusterCredentials, token string) bool

// Verifiers holds each cloud's adapter by the distribution of the clusters
// the cloud creates. Every adapter is registered while the servers are built,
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
	srv := server.New(g.api)
	srv.SetPreDispatch(g.Authenticate)
	srv.SetNotImplemented(g.api.ServeHTTP)

	return srv
}

// Authenticate is the pre-dispatch stage. It lets the request through, or
// writes the Kubernetes Status a real apiserver answers and stops it: 401
// Unauthorized for a token the cluster does not accept, and for an anonymous
// request 401 on EKS (anonymous access is limited to health endpoints there)
// and 403 Forbidden elsewhere, where system:anonymous may read only the health
// endpoints and /version.
func (g *Gate) Authenticate(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	token, present := bearerToken(r)

	if present && g.isAdmin(token) {
		return r, true
	}

	uid, rest, ok := clusterPath(r.URL.Path)
	if !ok {
		writeStatus(w, http.StatusUnauthorized, metav1.StatusReasonUnauthorized, "Unauthorized")
		return r, false
	}

	cluster, known := g.api.Credentials(uid)
	if !known || publicPath(r.Method, rest, cluster) {
		// An unknown cluster is answered 404 by the data plane.
		return r, true
	}

	if !present {
		return r, g.anonymous(w, r.Method, rest, cluster)
	}

	if g.accepts(r, uid, cluster, token) {
		return r, true
	}

	writeStatus(w, http.StatusUnauthorized, metav1.StatusReasonUnauthorized, "Unauthorized")

	return r, false
}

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
// public. It reports whether the request may go on.
func (*Gate) anonymous(w http.ResponseWriter, method, rest string, cluster k8s.ClusterCredentials) bool {
	if cluster.Distribution == k8s.DistributionEKS {
		writeStatus(w, http.StatusUnauthorized, metav1.StatusReasonUnauthorized, "Unauthorized")
		return false
	}

	if isRead(method) && (rest == "/version" || rest == "/version/") {
		return true
	}

	writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden,
		`forbidden: User "system:anonymous" cannot `+verb(method)+` path "`+rest+`"`)

	return false
}

// publicPath reports whether a cluster serves rest to anyone: the health
// endpoints, and on OpenShift the OAuth server a client signs in at.
func publicPath(method, rest string, cluster k8s.ClusterCredentials) bool {
	if isRead(method) && k8s.IsHealthPath(rest) {
		return true
	}

	return cluster.Flavor == k8s.FlavorOpenShift && k8s.IsOpenShiftOAuthPath(rest)
}

// clusterPath splits /k8s/<uid>/<rest> into the cluster uid and the rest.
func clusterPath(p string) (uid, rest string, ok bool) {
	tail, found := strings.CutPrefix(p, clusterPrefix)
	if !found {
		return "", "", false
	}

	uid, rest, found = strings.Cut(tail, "/")
	if !found || uid == "" {
		return "", "", false
	}

	return uid, "/" + rest, true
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

// verb is the authorizer verb of a non-resource request.
func verb(method string) string {
	switch method {
	case http.MethodPost:
		return "create"
	case http.MethodPut:
		return "update"
	case http.MethodPatch:
		return "patch"
	case http.MethodDelete:
		return "delete"
	default:
		return "get"
	}
}

// writeStatus writes a Kubernetes Status error.
func writeStatus(w http.ResponseWriter, code int, reason metav1.StatusReason, message string) {
	st := metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure,
		Message:  message,
		Reason:   reason,
		Code:     int32(code), //nolint:gosec // an HTTP status code fits in int32.
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(st)
}
