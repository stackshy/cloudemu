package kusto

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	switch r.Method {
	case http.MethodPut:
		h.createCluster(w, r, kp)
	case http.MethodPatch:
		h.updateCluster(w, r, kp)
	case http.MethodGet:
		h.getCluster(w, kp)
	case http.MethodDelete:
		h.deleteCluster(w, kp)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

// createCluster serves the PUT LRO. armkusto's ClustersClient.BeginCreateOrUpdate
// wraps this in a poller; returning a synchronous 201/200 whose body already
// carries provisioningState=Succeeded (and no Azure-AsyncOperation/Location
// header) makes PollUntilDone terminate on the first poll, so the poller (a
// real Kusto create is a long LRO) never hangs.
func (h *Handler) createCluster(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	var req createClusterRequest
	if !decodeBody(w, r, &req) {
		return
	}

	location := req.Location
	if location == "" {
		location = defaultLocation
	}

	now := time.Now().UTC()

	h.mu.Lock()

	if existing, ok := h.clusters.Get(clusterKey(kp.sub, kp.rg, kp.cluster)); ok && !sameLocation(existing.Location, location) {
		// A tracked resource cannot change region, so an update that names
		// another one is refused before it can collide with a same-named cluster.
		h.mu.Unlock()
		writeLocationChange(w, existing.Location, location)

		return
	}

	if h.nameTakenInLocation(kp, location) {
		// The name is a DNS label per location, so a cluster of the same name
		// in the same location elsewhere owns it; the owner is left untouched.
		h.mu.Unlock()
		azurearm.WriteError(w, http.StatusConflict, "Conflict",
			"Cluster name '"+kp.cluster+"' is already in use in location '"+location+"'.")

		return
	}

	c, existed := h.clusters.Get(clusterKey(kp.sub, kp.rg, kp.cluster))

	if !existed {
		c = &clusterState{
			Name:          kp.cluster,
			Subscription:  kp.sub,
			ResourceGroup: kp.rg,
			State:         stateRunning,
			CreatedAt:     now,
			Databases:     map[string]*databaseState{},
		}
	}

	c.Location = location
	c.Tags = maps.Clone(req.Tags)
	c.Zones = slices.Clone(req.Zones)
	c.SKU = normalizeSKU(req.SKU)
	c.Properties = req.Properties
	applyClusterDefaults(&c.Properties)
	c.UpdatedAt = now
	h.clusters.Set(clusterKey(kp.sub, kp.rg, kp.cluster), c)

	resource := toClusterResource(c)
	h.mu.Unlock()

	// ARM PUT of a new resource returns 201 Created; an in-place update of an
	// existing one returns 200.
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}

	azurearm.WriteJSON(w, status, resource)
}

// nameTakenInLocation reports whether a cluster of kp's name already exists in
// location under a different group. Callers hold h.mu.
func (h *Handler) nameTakenInLocation(kp kustoPath, location string) bool {
	for _, c := range h.clusters.All() {
		if !strings.EqualFold(c.Name, kp.cluster) || !sameLocation(c.Location, location) {
			continue
		}

		if !strings.EqualFold(c.Subscription, kp.sub) || !strings.EqualFold(c.ResourceGroup, kp.rg) {
			return true
		}
	}

	return false
}

// writeLocationChange answers an update that moves an existing cluster to
// another region with the 409 InvalidResourceLocation other Azure handlers use.
func writeLocationChange(w http.ResponseWriter, current, requested string) {
	azurearm.WriteError(w, http.StatusConflict, "InvalidResourceLocation",
		"The provided location '"+requested+"' is not the same as the existing resource location '"+current+"'.")
}

// sameLocation compares region names the way ARM does: "West US" and "westus"
// are one region.
func sameLocation(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }

	return norm(a) == norm(b)
}

// updateCluster serves the ARM PATCH (ClustersClient.Update / ClusterUpdate):
// the tags object is replaced wholesale when present (resource-level ARM tag
// PATCH is replace, not deep-merge), sku / zones / location are replaced when
// supplied, the mutable cluster properties are overlaid (shallow patch), and
// every untouched field, including the synthesized URIs and run state, is
// preserved. A PATCH on a missing cluster is a 404.
func (h *Handler) updateCluster(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	var req updateClusterRequest
	if !decodeBody(w, r, &req) {
		return
	}

	h.mu.Lock()

	c, ok := h.lookupCluster(kp)
	if !ok {
		h.mu.Unlock()
		writeClusterNotFound(w, kp.cluster)

		return
	}

	if req.Location != "" && !sameLocation(c.Location, req.Location) {
		h.mu.Unlock()
		writeLocationChange(w, c.Location, req.Location)

		return
	}

	if req.Tags != nil {
		c.Tags = maps.Clone(req.Tags)
	}

	if req.SKU != nil {
		c.SKU = normalizeSKU(req.SKU)
	}

	if req.Zones != nil {
		c.Zones = slices.Clone(req.Zones)
	}

	if req.Properties != nil {
		applyClusterPropsPatch(&c.Properties, req.Properties)
	}

	c.UpdatedAt = time.Now().UTC()
	resource := toClusterResource(c)
	h.mu.Unlock()

	azurearm.WriteJSON(w, http.StatusOK, resource)
}

func (h *Handler) getCluster(w http.ResponseWriter, kp kustoPath) {
	h.mu.RLock()

	c, ok := h.lookupCluster(kp)
	if !ok {
		h.mu.RUnlock()
		writeClusterNotFound(w, kp.cluster)

		return
	}

	resource := toClusterResource(c)
	h.mu.RUnlock()

	azurearm.WriteJSON(w, http.StatusOK, resource)
}

// deleteCluster serves the DELETE LRO. A synchronous 200 (deleted) or 204
// (already absent) with no async header makes armkusto's BeginDelete poller
// terminate on the first poll. The cascade is implicit: the cluster state owns
// every database it holds.
func (h *Handler) deleteCluster(w http.ResponseWriter, kp kustoPath) {
	h.mu.Lock()

	if _, ok := h.lookupCluster(kp); !ok {
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

		return
	}

	h.clusters.Delete(clusterKey(kp.sub, kp.rg, kp.cluster))
	h.mu.Unlock()

	w.WriteHeader(http.StatusOK)
}

// setClusterState serves the Start/Stop LROs by flipping the cluster's state.
// It returns a synchronous 200 with no async header so the BeginStart/BeginStop
// poller finalizes on the first poll.
func (h *Handler) setClusterState(w http.ResponseWriter, kp kustoPath, state string) {
	h.mu.Lock()

	c, ok := h.lookupCluster(kp)
	if !ok {
		h.mu.Unlock()
		writeClusterNotFound(w, kp.cluster)

		return
	}

	c.State = state
	c.UpdatedAt = time.Now().UTC()
	h.mu.Unlock()

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request, kp kustoPath) {
	if r.Method != http.MethodGet {
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}

	h.mu.RLock()

	resources := make([]any, 0)

	for _, c := range h.clusters.SortedValues() {
		if !strings.EqualFold(c.Subscription, kp.sub) {
			continue
		}

		if kp.rg != "" && !strings.EqualFold(c.ResourceGroup, kp.rg) {
			continue
		}

		resources = append(resources, toClusterResource(c))
	}

	h.mu.RUnlock()

	azurearm.WriteJSON(w, http.StatusOK, paginate(r, resources))
}

// applyClusterDefaults fills the cluster property fields real Azure always
// reports on GET but that a create request may omit, so the emulated cluster
// echoes the same computed shape a real one does. Only unset fields are filled:
// a value the caller supplied (including an explicit false) is preserved.
func applyClusterDefaults(p *clusterProperties) {
	if p.EngineType == "" {
		p.EngineType = defaultEngineType
	}

	if p.PublicNetworkAccess == "" {
		p.PublicNetworkAccess = publicNetworkAccessEnabled
	}

	if p.EnableAutoStop == nil {
		p.EnableAutoStop = boolPtr(true)
	}

	if p.EnableStreamingIngest == nil {
		p.EnableStreamingIngest = boolPtr(false)
	}

	if p.EnableDiskEncryption == nil {
		p.EnableDiskEncryption = boolPtr(false)
	}

	if p.EnableDoubleEncryption == nil {
		p.EnableDoubleEncryption = boolPtr(false)
	}

	if p.EnablePurge == nil {
		p.EnablePurge = boolPtr(false)
	}
}

func boolPtr(b bool) *bool { return &b }

func normalizeSKU(in *kustoSKU) kustoSKU {
	if in == nil || in.Name == "" {
		return kustoSKU{Name: "Standard_D11_v2", Tier: "Standard"}
	}

	out := *in
	if out.Tier == "" {
		out.Tier = "Standard"
	}

	return out
}

// applyClusterPropsPatch overlays the client-mutable properties of a
// ClusterUpdate onto the existing cluster properties in place. Server-computed
// fields (state, URIs, provisioningState) are left untouched: toClusterResource
// recomputes them.
func applyClusterPropsPatch(dst, patch *clusterProperties) {
	if patch.EngineType != "" {
		dst.EngineType = patch.EngineType
	}

	if patch.PublicNetworkAccess != "" {
		dst.PublicNetworkAccess = patch.PublicNetworkAccess
	}

	if patch.EnableStreamingIngest != nil {
		dst.EnableStreamingIngest = patch.EnableStreamingIngest
	}

	if patch.EnableDiskEncryption != nil {
		dst.EnableDiskEncryption = patch.EnableDiskEncryption
	}

	if patch.EnableDoubleEncryption != nil {
		dst.EnableDoubleEncryption = patch.EnableDoubleEncryption
	}

	if patch.EnablePurge != nil {
		dst.EnablePurge = patch.EnablePurge
	}

	if patch.EnableAutoStop != nil {
		dst.EnableAutoStop = patch.EnableAutoStop
	}
}

func toClusterResource(c *clusterState) clusterResource {
	created := c.CreatedAt
	updated := c.UpdatedAt
	sku := c.SKU

	props := c.Properties
	props.ProvisioningState = provisioningSucceeded
	props.State = c.State
	props.URI = "https://" + c.Name + "." + c.Location + kustoHost
	props.DataIngestionURI = "https://" + ingestPrefix + c.Name + "." + c.Location + kustoHost

	return clusterResource{
		ID:       azurearm.BuildResourceID(c.Subscription, c.ResourceGroup, providerName, idSegClusters, c.Name),
		Name:     c.Name,
		Type:     clusterResourceType,
		Location: c.Location,
		Tags:     c.Tags,
		SKU:      &sku,
		Zones:    c.Zones,
		SystemData: &systemData{
			CreatedAt:      &created,
			CreatedByType:  "Application",
			LastModifiedAt: &updated,
		},
		Properties: props,
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil && err != io.EOF {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidRequestContent", err.Error())
		return false
	}

	return true
}
