package kusto

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	switch r.Method {
	case http.MethodPut:
		h.createCluster(w, r, kp)
	case http.MethodPatch:
		h.updateCluster(w, r, kp)
	case http.MethodGet:
		h.getCluster(w, r, kp)
	case http.MethodDelete:
		existed, err := h.kusto.DeleteCluster(r.Context(), kp.ref())
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// createCluster serves the cluster PUT. The body already reports
// provisioningState Succeeded, so the SDK's poller ends on this response.
func (h *Handler) createCluster(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	var req clusterRequest
	if !decodeBody(w, r, &req) {
		return
	}

	c, isNew, err := h.kusto.CreateOrUpdateCluster(r.Context(), kp.ref(), req.input())
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, created(isNew), toClusterResource(c))
}

// updateCluster serves the cluster PATCH: what the body names is replaced, the
// tags as a whole.
func (h *Handler) updateCluster(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	var req clusterRequest
	if !decodeBody(w, r, &req) {
		return
	}

	c, err := h.kusto.UpdateCluster(r.Context(), kp.ref(), req.input())
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toClusterResource(c))
}

func (h *Handler) getCluster(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	c, err := h.kusto.GetCluster(r.Context(), kp.ref())
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toClusterResource(c))
}

// setClusterState serves start and stop with set.
func (*Handler) setClusterState(
	w http.ResponseWriter, r *http.Request, kp kustoPath, set func(context.Context, driver.ClusterRef) error,
) {
	if err := set(r.Context(), kp.ref()); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	clusters, err := h.kusto.ListClusters(r.Context(), kp.sub, kp.rg)
	if err != nil {
		writeErr(w, err)
		return
	}

	resources := make([]any, len(clusters))
	for i := range clusters {
		resources[i] = toClusterResource(&clusters[i])
	}

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, resources))
}

func (req *clusterRequest) input() driver.ClusterInput {
	in := driver.ClusterInput{
		Location: req.Location, Tags: req.Tags, Zones: req.Zones,
		Settings: driver.ClusterSettings{
			EngineType:             req.Properties.EngineType,
			PublicNetworkAccess:    req.Properties.PublicNetworkAccess,
			PublicIPType:           req.Properties.PublicIPType,
			RestrictOutbound:       req.Properties.RestrictOutbound,
			EnableStreamingIngest:  req.Properties.EnableStreamingIngest,
			EnableDiskEncryption:   req.Properties.EnableDiskEncryption,
			EnableDoubleEncryption: req.Properties.EnableDoubleEncryption,
			EnablePurge:            req.Properties.EnablePurge,
			EnableAutoStop:         req.Properties.EnableAutoStop,
		},
	}

	if req.SKU != nil {
		in.SKU = &driver.SKU{Name: req.SKU.Name, Tier: req.SKU.Tier, Capacity: req.SKU.Capacity}
	}

	return in
}

func toClusterResource(c *driver.Cluster) clusterResource {
	return clusterResource{
		ID:       azurearm.BuildResourceID(c.Subscription, c.ResourceGroup, providerName, idSegClusters, c.Name),
		Name:     c.Name,
		Type:     clusterResourceType,
		Location: c.Location,
		Tags:     c.Tags,
		SKU:      &kustoSKU{Name: c.SKU.Name, Tier: c.SKU.Tier, Capacity: c.SKU.Capacity},
		Zones:    c.Zones,
		SystemData: &systemData{
			CreatedAt:      &c.CreatedAt,
			CreatedByType:  "Application",
			LastModifiedAt: &c.UpdatedAt,
		},
		Properties: clusterProperties{
			ProvisioningState:      provisioningSucceeded,
			State:                  c.State,
			URI:                    c.URI,
			DataIngestionURI:       c.DataIngestionURI,
			EngineType:             c.Settings.EngineType,
			PublicNetworkAccess:    c.Settings.PublicNetworkAccess,
			PublicIPType:           c.Settings.PublicIPType,
			RestrictOutbound:       c.Settings.RestrictOutbound,
			EnableStreamingIngest:  c.Settings.EnableStreamingIngest,
			EnableDiskEncryption:   c.Settings.EnableDiskEncryption,
			EnableDoubleEncryption: c.Settings.EnableDoubleEncryption,
			EnablePurge:            c.Settings.EnablePurge,
			EnableAutoStop:         c.Settings.EnableAutoStop,
		},
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil && err != io.EOF {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return false
	}

	return true
}
