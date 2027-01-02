// Package snapshots serves Azure ARM Microsoft.Compute/snapshots requests.
package snapshots

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	providerName    = "Microsoft.Compute"
	resourceType    = "snapshots"
	armNameTag      = "cloudemu:azureSnapshotName"
	rgTag           = "cloudemu:azureRG"
	subTag          = "cloudemu:azureSub" // the subscription a resource was created in
	createOptionTag = "cloudemu:createOption"
	sourceIDTag     = "cloudemu:sourceResourceId"
)

// Handler serves Microsoft.Compute/snapshots requests.
type Handler struct {
	compute computedriver.Compute
}

// New returns a snapshots handler. The driver's Snapshot* methods provide
// the underlying storage.
func New(c computedriver.Compute) *Handler {
	return &Handler{compute: c}
}

// claims returns true for ARM snapshots paths.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return rp.Provider == providerName && rp.ResourceType == resourceType
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceType)
}

// ServeHTTP routes the request based on method and path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	if rp.ResourceName == "" {
		h.serveCollection(w, r, rp)
		return
	}

	if isAccessAction(&rp) {
		h.serveAction(w, r, rp)
		return
	}

	if azurearm.GuardLeaf(w, r, &rp) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, rp)
	case http.MethodPatch:
		h.update(w, r, rp)
	case http.MethodGet:
		h.get(w, r, rp)
	case http.MethodDelete:
		h.delete(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "not implemented: "+r.Method+" "+r.URL.Path))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "not implemented: "+r.Method+" "+r.URL.Path))

		return
	}

	snaps, err := h.compute.DescribeSnapshots(r.Context(), nil)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]snapshotResponse, 0, len(snaps))

	for i := range snaps {
		if rp.ResourceGroup != "" && !strings.EqualFold(tagOr(snaps[i].Tags, rgTag, ""), rp.ResourceGroup) {
			continue
		}

		name := tagOr(snaps[i].Tags, armNameTag, snaps[i].ID)
		scope := rp
		// A subscription-wide list has no resource group in its path, so the id
		// takes the group the resource is in.
		scope.ResourceGroup = tagOr(snaps[i].Tags, rgTag, rp.ResourceGroup)
		scope.ResourceName = name
		out = append(out, toSnapshotResponse(&snaps[i], scope, computedriver.ResourceLocationOf(h.compute, "")))
	}

	azurearm.WriteJSON(w, http.StatusOK, snapshotListResponse{Value: out})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req snapshotRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	submittedSource := sourceVolumeID(req.Properties.CreationData)

	named, err := h.named()
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	driverVolID, err := named.SnapshotSource(r.Context(), submittedSource)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	cfg := computedriver.SnapshotConfig{
		VolumeID:    driverVolID,
		Description: rp.ResourceName,
		Tags: mergeSnapshotTags(
			req.Tags, rp.ResourceName, rp.ResourceGroup, rp.Subscription,
			createOptionOr(req.Properties.CreationData), submittedSource,
		),
	}

	// ARM CreateOrUpdate is idempotent: replace an existing snapshot in place
	// rather than accumulating a duplicate under the same name.
	if existing, findErr := h.find(r.Context(), rp); findErr == nil {
		_ = h.compute.DeleteSnapshot(opdriver.WithoutSlot(r.Context()), existing.ID)
	}

	snap, err := h.compute.CreateSnapshot(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	location := computedriver.ResourceLocationOf(h.compute, req.Location)

	body := toSnapshotResponse(snap, rp, location)

	writeSnapshotAsync(w, r, body)
}

// createOptionOr returns the submitted createOption, defaulting to "Copy" (the
// only source-backed option snapshots support) when unset.
func createOptionOr(c *creationData) string {
	if c != nil && c.CreateOption != "" {
		return c.CreateOption
	}

	return "Copy"
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	snap, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toSnapshotResponse(snap, rp, computedriver.ResourceLocationOf(h.compute, "")))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) delete(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	snap, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err := h.compute.DeleteSnapshot(r.Context(), snap.ID); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeSnapshotAsync(w, r, nil)
}

// named returns the calls that find a disk, snapshot or image by ARM name.
func (h *Handler) named() (computedriver.AzureNamedStorage, error) {
	n, ok := h.compute.(computedriver.AzureNamedStorage)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "snapshots are not supported")
	}

	return n, nil
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) find(ctx context.Context, rp azurearm.ResourcePath) (*computedriver.SnapshotInfo, error) {
	n, err := h.named()
	if err != nil {
		return nil, err
	}

	return n.FindSnapshot(ctx, rp.ResourceGroup, rp.ResourceName)
}

//nolint:gocritic // rp is a request-scoped value
func toSnapshotResponse(snap *computedriver.SnapshotInfo, rp azurearm.ResourcePath, location string) snapshotResponse {
	name := tagOr(snap.Tags, armNameTag, rp.ResourceName)

	createOption := tagOr(snap.Tags, createOptionTag, "Copy")
	sourceID := tagOr(snap.Tags, sourceIDTag, snap.VolumeID)

	return snapshotResponse{
		ID:       azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, name),
		Name:     name,
		Type:     providerName + "/" + resourceType,
		Location: location,
		Tags:     stripInternalTags(snap.Tags),
		Properties: snapshotResponseProps{
			ProvisioningState: "Succeeded",
			DiskSizeGB:        snap.Size,
			DiskState:         "ReadyToUpload",
			CreationData: &creationData{
				CreateOption:     createOption,
				SourceResourceID: sourceID,
			},
		},
	}
}

func sourceVolumeID(c *creationData) string {
	if c == nil {
		return ""
	}

	if c.SourceResourceID != "" {
		return c.SourceResourceID
	}

	return c.SourceURI
}

// snapExtraSlots is the headroom for the cloudemu-internal tags
// mergeSnapshotTags inserts (name, resource group, createOption, source id).
const snapExtraSlots = 4

func mergeSnapshotTags(
	in map[string]string, name, resourceGroup, subscription, createOption, sourceID string,
) map[string]string {
	out := make(map[string]string, len(in)+snapExtraSlots)

	for k, v := range in {
		out[k] = v
	}

	out[armNameTag] = name

	if resourceGroup != "" {
		out[rgTag] = resourceGroup
	}

	if subscription != "" {
		out[subTag] = subscription
	}

	if createOption != "" {
		out[createOptionTag] = createOption
	}

	if sourceID != "" {
		out[sourceIDTag] = sourceID
	}

	return out
}

func tagOr(m map[string]string, key, fallback string) string {
	if v, ok := m[key]; ok {
		return v
	}

	return fallback
}

func stripInternalTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))

	for k, v := range in {
		if k == armNameTag || k == rgTag || k == subTag || k == createOptionTag || k == sourceIDTag {
			continue
		}

		out[k] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// writeSnapshotAsync answers 202 with the poll URLs of the operation, and body when
// it is not nil.
func writeSnapshotAsync(w http.ResponseWriter, r *http.Request, body any) {
	azurearm.AcceptAsync(w, r)

	if body != nil {
		azurearm.WriteJSON(w, http.StatusAccepted, body)
		return
	}

	w.WriteHeader(http.StatusAccepted)
}
