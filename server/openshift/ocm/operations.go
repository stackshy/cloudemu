package ocm

import (
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
)

// serveToken mints an SSO access token for any credentials, so `rosa login`
// (client-credentials or offline-token grant) succeeds against the emulator.
func (*Handler) serveToken(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, tokenResponse{
		AccessToken: "cloudemu-ocm-" + idgen.GenerateID(""),
		TokenType:   "Bearer",
		ExpiresIn:   900,
		Scope:       "openid",
	})
}

func (h *Handler) createCluster(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name          string   `json:"name"`
		Region        *ocmLink `json:"region"`
		CloudProvider *ocmLink `json:"cloud_provider"`
		Version       *ocmLink `json:"version"`
		Product       *ocmLink `json:"product"`
	}

	if !decodeJSON(w, r, &body) {
		return
	}

	in := ocm.ClusterInput{Name: body.Name}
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
		writeOCMError(w, http.StatusBadRequest, err.Error())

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

	start := min((page-1)*size, len(matched))
	end := min(start+size, len(matched))
	items := matched[start:end]

	writeJSON(w, http.StatusOK, ocmClusterList{
		Kind: "ClusterList", Page: page, Size: len(items), Total: len(matched), Items: items,
	})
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

func (h *Handler) getCredentials(w http.ResponseWriter, _ *http.Request, id string) {
	kubeconfig, err := h.be.Kubeconfig(id)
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
		writeOCMError(w, http.StatusBadRequest, "invalid request body: "+err.Error())

		return false
	}

	return true
}

// writeOCMError writes the OCM error envelope. Real OCM uses the numeric HTTP
// status as the error id, builds the code from it (CLUSTERS-MGMT-404) and
// links the error under /api/clusters_mgmt/v1/errors/{id}.
func writeOCMError(w http.ResponseWriter, status int, reason string) {
	id := strconv.Itoa(status)
	writeJSON(w, status, ocmError{
		Kind: "Error", ID: id, Href: ocmErrorsPath + id, Code: "CLUSTERS-MGMT-" + id, Reason: reason,
	})
}

// writeCErr maps a cloudemu error to the OCM error envelope + HTTP status.
func writeCErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError

	switch {
	case cerrors.IsNotFound(err):
		status = http.StatusNotFound
	case cerrors.IsInvalidArgument(err):
		status = http.StatusBadRequest
	case cerrors.IsAlreadyExists(err):
		status = http.StatusConflict
	}

	writeOCMError(w, status, err.Error())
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
