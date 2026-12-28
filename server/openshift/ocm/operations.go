package ocm

import (
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awsregions"
	ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

func (h *Handler) createCluster(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name          string            `json:"name"`
		Region        *ocmLink          `json:"region"`
		CloudProvider *ocmLink          `json:"cloud_provider"`
		Version       *ocmLink          `json:"version"`
		Product       *ocmLink          `json:"product"`
		Properties    map[string]string `json:"properties"`
		AWS           *ocmAWS           `json:"aws"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	in := ocmdriver.ClusterInput{Name: body.Name, Properties: body.Properties}
	if body.AWS != nil && body.AWS.STS != nil {
		in.STSRoleARN = body.AWS.STS.RoleARN
		in.STSSupportRoleARN = body.AWS.STS.SupportRoleARN
	}

	if body.Region != nil {
		in.Region = body.Region.ID
	}

	if body.CloudProvider != nil {
		in.CloudProvider = body.CloudProvider.ID
	}

	if body.Product != nil {
		in.Product = body.Product.ID
	}

	if body.Version != nil {
		in.Version = normalizeVersion(body.Version.ID)
	}

	cluster, err := h.be.CreateCluster(r.Context(), in)
	if err != nil {
		writeCErr(w, err)

		return
	}

	writeJSON(w, http.StatusCreated, toOCMCluster(cluster))
}

func (h *Handler) getCluster(w http.ResponseWriter, r *http.Request, id string) {
	cluster, err := h.be.GetCluster(r.Context(), id)
	if err != nil {
		writeCErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, toOCMCluster(cluster))
}

// defaultListSize is the page size OCM uses when the caller sends none.
const defaultListSize = 100

func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	match, err := parseSearch(q.Get("search"))
	if err != nil {
		writeCErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))

		return
	}

	all := h.be.ListClusters(r.Context())
	matched := make([]ocmCluster, 0, len(all))

	for i := range all {
		if match(&all[i]) {
			matched = append(matched, toOCMCluster(&all[i]))
		}
	}

	page := queryPositiveInt(q.Get("page"), 1)
	size := queryPositiveInt(q.Get("size"), defaultListSize)

	start, end := pageBounds(page, size, len(matched))
	items := matched[start:end]

	writeJSON(w, http.StatusOK, ocmClusterList{
		Kind: "ClusterList", Page: page, Size: len(items), Total: len(matched), Items: items,
	})
}

// pageBounds returns the slice bounds of 1-based page of size items out of n,
// without overflow: a page past the end is empty, however large page and size are.
func pageBounds(page, size, n int) (start, end int) {
	start = n
	if page-1 <= n/size {
		start = min((page-1)*size, n) // (page-1)*size <= n here, so it cannot overflow.
	}

	return start, start + min(size, n-start)
}

// queryPositiveInt parses a positive integer query value, else returns def.
func queryPositiveInt(v string, def int) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return def
	}

	return n
}

func (h *Handler) deleteCluster(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.be.DeleteCluster(r.Context(), id); err != nil {
		writeCErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) getCredentials(w http.ResponseWriter, r *http.Request, id string) {
	kubeconfig, err := h.be.Kubeconfig(r.Context(), id)
	if err != nil {
		writeCErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, ocmCredentials{Kind: "Credentials", Kubeconfig: string(kubeconfig)})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid request body: "+err.Error()))

		return false
	}

	return true
}

// normalizeVersion strips OCM's "openshift-v" version-id prefix to a bare
// semver ("openshift-v4.16.0" -> "4.16.0"), leaving bare versions unchanged.
func normalizeVersion(id string) string {
	const prefix = "openshift-v"
	if len(id) > len(prefix) && id[:len(prefix)] == prefix {
		return id[len(prefix):]
	}

	return id
}

// serveAWSRegions lists the commercial AWS regions as OCM CloudRegions. rosa
// compares its AWS client's region with these IDs before most commands.
func serveAWSRegions(w http.ResponseWriter) {
	ids := awsregions.Commercial()
	items := make([]ocmRegion, 0, len(ids))

	for _, id := range ids {
		items = append(items, ocmRegion{
			Kind: "CloudRegion", ID: id, Href: awsRegionsPath + "/" + id, DisplayName: id, Enabled: true,
			CloudProvider: ocmLink{Kind: "CloudProviderLink", ID: "aws"},
		})
	}

	writeJSON(w, http.StatusOK, ocmRegionList{Kind: "CloudRegionList", Page: 1, Size: len(items), Total: len(items), Items: items})
}

// getClusterStatus serves clusters/{id}/status, the cluster's state that rosa
// reads before it deletes a cluster.
func (h *Handler) getClusterStatus(w http.ResponseWriter, r *http.Request, id string) {
	cluster, err := h.be.GetCluster(r.Context(), id)
	if err != nil {
		writeCErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, ocmClusterStatus{
		Kind: "ClusterStatus", ID: cluster.ID, Href: clustersHref + cluster.ID + "/status", State: cluster.State,
	})
}
