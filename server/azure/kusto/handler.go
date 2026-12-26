// Package kusto serves Azure Data Explorer (Microsoft.Kusto): the ARM control
// plane of clusters and databases, and the query endpoint clients reach at
// <cluster>.<region>.kusto.windows.net.
//
// The query endpoint runs control commands (/v1/rest/mgmt) and queries that
// name a table. Any other query answers 501.
package kusto

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

const (
	providerName        = "Microsoft.Kusto"
	segClusters         = "clusters"
	segDatabases        = "databases"
	segStart            = "start"
	segStop             = "stop"
	clusterResourceType = "Microsoft.Kusto/Clusters"
	dbResourceType      = "Microsoft.Kusto/Clusters/Databases"

	maxBodyBytes = 1 << 20

	// namePairLen is the length of a {keyword}/{value} pair such as clusters/{c}.
	namePairLen = 2

	// listPageSize is how many entities a list returns before emitting a nextLink.
	listPageSize = 100
	// skipParam is the query parameter a paged list request carries to resume at
	// an offset, mirroring the $skip nextLink real Azure returns.
	skipParam = "$skip"
)

// Handler serves the ARM control plane.
type Handler struct {
	kusto driver.Kusto
}

// New returns a control-plane handler over k.
func New(k driver.Kusto) *Handler {
	return &Handler{kusto: k}
}

// PurgeResourceGroup deletes every cluster of a resource group, for the
// resource-group cascade delete.
func (h *Handler) PurgeResourceGroup(ctx context.Context, subscription, resourceGroup string) error {
	return h.kusto.PurgeResourceGroup(ctx, subscription, resourceGroup)
}

// kustoPath is a parsed Kusto ARM URL. segs holds the path segments that follow
// the cluster name (e.g. ["start"] or ["databases","mydb"]).
type kustoPath struct {
	sub     string
	rg      string
	cluster string
	segs    []string
}

// ref names the cluster of the path.
func (kp kustoPath) ref() driver.ClusterRef {
	return driver.ClusterRef{Subscription: kp.sub, ResourceGroup: kp.rg, Name: kp.cluster}
}

// parseKustoPath parses a Kusto ARM path. ok is false for non-Kusto paths and
// for malformed provider paths.
func parseKustoPath(urlPath string) (kustoPath, bool) {
	parts := strings.Split(strings.Trim(urlPath, "/"), "/")

	providerIdx, ok := findProvider(parts)
	if !ok {
		return kustoPath{}, false
	}

	kp := parseScope(parts, providerIdx)

	rest := parts[providerIdx+namePairLen:]
	if len(rest) == 0 || !strings.EqualFold(rest[0], segClusters) {
		return kustoPath{}, false
	}

	if len(rest) >= namePairLen {
		kp.cluster = rest[1]
		kp.segs = rest[namePairLen:]
	}

	return kp, true
}

// findProvider returns the index of the "providers" segment when it is
// immediately followed by the Kusto provider name.
func findProvider(parts []string) (int, bool) {
	for i, s := range parts {
		if !strings.EqualFold(s, "providers") {
			continue
		}

		if i+1 < len(parts) && strings.EqualFold(parts[i+1], providerName) {
			return i, true
		}

		return 0, false
	}

	return 0, false
}

// parseScope reads the subscription and resource group from the segments that
// precede the providers segment.
func parseScope(parts []string, providerIdx int) kustoPath {
	kp := kustoPath{}

	for i := 0; i+1 < providerIdx; i++ {
		switch {
		case strings.EqualFold(parts[i], "subscriptions"):
			kp.sub = parts[i+1]
		case strings.EqualFold(parts[i], "resourceGroups"):
			kp.rg = parts[i+1]
		}
	}

	return kp
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts Kusto ARM paths.
func (*Handler) claims(r *http.Request) bool {
	_, ok := parseKustoPath(r.URL.Path)

	return ok
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, segClusters)
}

// ServeHTTP routes by URL shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	kp, ok := parseKustoPath(r.URL.Path)
	if !ok {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "malformed ARM path")
		return
	}

	switch {
	case kp.cluster == "":
		h.listClusters(w, r, kp)
	case len(kp.segs) == 0:
		h.serveCluster(w, r, kp)
	default:
		h.serveClusterChild(w, r, kp)
	}
}

// serveClusterChild dispatches the routes under a cluster.
func (h *Handler) serveClusterChild(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	switch {
	case eq(kp.segs[0], segStart):
		h.setClusterState(w, r, kp, h.kusto.StartCluster)
	case eq(kp.segs[0], segStop):
		h.setClusterState(w, r, kp, h.kusto.StopCluster)
	case eq(kp.segs[0], segDatabases) && len(kp.segs) == 1:
		h.listDatabases(w, r, kp)
	case eq(kp.segs[0], segDatabases) && len(kp.segs) == namePairLen:
		h.serveDatabase(w, r, kp, kp.segs[1])
	default:
		azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented", "unsupported path")
	}
}

func eq(a, b string) bool { return strings.EqualFold(a, b) }

// created is the status of a PUT: 201 for a new resource, 200 for an update.
func created(isNew bool) int {
	if isNew {
		return http.StatusCreated
	}

	return http.StatusOK
}

// writeDeleted answers a delete: 200 when the resource existed, 204 when it
// did not. Without an async header the SDK's poller ends on this response.
func writeDeleted(w http.ResponseWriter, existed bool, err error) {
	switch {
	case err != nil:
		writeErr(w, err)
	case existed:
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// writeErr answers a driver error. The only failed precondition is a changed
// location, which ARM reports with its own code.
func writeErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		azurearm.WriteError(w, http.StatusConflict, "InvalidResourceLocation", cerrors.Message(err))
		return
	}

	azurearm.WriteCErr(w, err)
}

// paginate returns the listPageSize-sized window of resources that starts at the
// request's $skip offset, emitting a nextLink when more items remain.
func paginate(r *http.Request, resources []any) listResponse {
	skip := paginationSkip(r)
	if skip >= len(resources) {
		return listResponse{Value: []any{}}
	}

	end := skip + listPageSize
	if end >= len(resources) {
		return listResponse{Value: resources[skip:]}
	}

	return listResponse{Value: resources[skip:end], NextLink: nextPageLink(r, end)}
}

func paginationSkip(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get(skipParam))
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// nextPageLink builds the absolute URL that continues a listing at offset skip,
// preserving the request path and query and overriding $skip.
func nextPageLink(r *http.Request, skip int) string {
	next := *r.URL
	next.Host = r.Host

	next.Scheme = "http"
	if r.TLS != nil {
		next.Scheme = "https"
	}

	q := next.Query()
	q.Set(skipParam, strconv.Itoa(skip))
	next.RawQuery = q.Encode()

	return next.String()
}
