package compute

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpDiskNameTag is the tag key used to round-trip the GCP disk name through
// the underlying compute driver, since the driver indexes by its own ID.
const gcpDiskNameTag = computedriver.GCPDiskNameTag

// gcpSnapshotNameTag is the tag we round-trip the snapshot name through.
const gcpSnapshotNameTag = computedriver.GCPSnapshotNameTag

// gcpDiskSourceImageTag round-trips the sourceImage URL the caller created the
// disk from, so a read echoes it (real GCP retains sourceImage/sourceImageId).
const gcpDiskSourceImageTag = computedriver.GCPDiskSourceImageTag

// diskRequest mirrors the subset of GCP compute#disk we accept on insert.
type diskRequest struct {
	Name        string            `json:"name"`
	SizeGb      flexInt           `json:"sizeGb,omitempty"`
	Type        string            `json:"type,omitempty"`
	SourceImage string            `json:"sourceImage,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`

	SourceSnapshot string `json:"sourceSnapshot,omitempty"`
	Description    string `json:"description,omitempty"`
}

// diskResponse mirrors the subset of compute#disk we return.
type diskResponse struct {
	Kind              string            `json:"kind"`
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	SizeGb            string            `json:"sizeGb"`
	Type              string            `json:"type"`
	Status            string            `json:"status"`
	Zone              string            `json:"zone"`
	SelfLink          string            `json:"selfLink"`
	SourceImage       string            `json:"sourceImage,omitempty"`
	SourceImageID     string            `json:"sourceImageId,omitempty"`
	Users             []string          `json:"users,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	LabelFingerprint  string            `json:"labelFingerprint,omitempty"`
	CreationTimestamp string            `json:"creationTimestamp,omitempty"`
	SourceSnapshot    string            `json:"sourceSnapshot,omitempty"`
	SourceSnapshotID  string            `json:"sourceSnapshotId,omitempty"`
	Description       string            `json:"description,omitempty"`
}

type diskListResponse struct {
	Kind          string         `json:"kind"`
	ID            string         `json:"id"`
	Items         []diskResponse `json:"items"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
	SelfLink      string         `json:"selfLink"`
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeZones {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "disks must be created in a zone"))
		return
	}

	var req diskRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	cfg, err := h.gce.NewDiskGCP(r.Context(), &computedriver.GCPNewDisk{
		Name: req.Name, Zone: rp.ScopeName, Type: req.Type, SizeGb: int(req.SizeGb),
		SourceImage: req.SourceImage, SourceSnapshot: req.SourceSnapshot, Description: req.Description, Labels: req.Labels,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if _, err = h.compute.CreateVolume(r.Context(), *cfg); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	vol, err := h.gce.FindDiskGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	users := h.diskUsersByName(r.Context(), host, rp.Project)

	gcprest.WriteJSON(w, http.StatusOK, toDiskResponse(vol, rp, host, users[rp.ResourceName]))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listDisks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	vols, err := h.compute.DescribeVolumes(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	users := h.diskUsersByName(r.Context(), host, rp.Project)
	out := make([]diskResponse, 0, len(vols))

	for i := range vols {
		if !diskInZone(&vols[i], rp.ScopeName) {
			continue
		}

		scope := rp
		name := tagOr(vols[i].Tags, gcpDiskNameTag, vols[i].ID)
		scope.ResourceName = name
		out = append(out, toDiskResponse(&vols[i], scope, host, users[name]))
	}

	items, next, ok := gcplist.FilterPage(w, r, out, func(d diskResponse) string { return d.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, diskListResponse{
		Kind:          "compute#diskList",
		ID:            "projects/" + rp.Project + "/zones/" + rp.ScopeName + "/disks",
		Items:         items,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, "disks", ""),
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	vol, err := h.gce.FindDiskGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Real GCP refuses to delete a disk still attached to an instance, returning
	// 400 resourceInUseByAnotherResource. attach flips the driver volume to
	// in-use (AttachedTo), so the same volume-store scan that populates users[]
	// on a read is the authoritative attachment view: reject while any instance
	// still references this disk. Delete succeeds once the disk detaches.
	host := hostFromRequest(r)
	if users := h.diskUsersByName(r.Context(), host, rp.Project); len(users[rp.ResourceName]) > 0 {
		diskLink := gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, rp.ScopeName, "disks", rp.ResourceName)
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.FailedPrecondition, gcprest.ReasonResourceInUse,
			"The disk resource '"+diskLink+"' is already being used by '"+users[rp.ResourceName][0]+"'"))

		return
	}

	if err := h.compute.DeleteVolume(r.Context(), vol.ID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.dropPolicy(r.Context(), rp)

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

// diskResizeRequest is the compute#disksResizeRequest body. sizeGb arrives as a
// quoted string from the typed clients and as a bare number from the Terraform
// provider, so flexInt accepts either.
type diskResizeRequest struct {
	SizeGb flexInt `json:"sizeGb,omitempty"`
}

// resizeDisk handles POST .../disks/{name}/resize, growing the disk to the
// requested size and returning a DONE Operation (GCP forbids shrinking).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resizeDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req diskResizeRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	vol, err := h.gce.FindDiskGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	resizer, ok := h.compute.(computedriver.GCPDisks)
	if !ok {
		writeNotImplemented(w, "disk resize")
		return
	}

	if err := resizer.ResizeVolumeGCP(r.Context(), vol.ID, int(req.SizeGb)); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

// applyResourceSetLabels enforces the labelFingerprint optimistic-concurrency
// check (a stale/mismatched fingerprint → 412 conditionNotMet), computes which
// existing user labels the new set drops, invokes mutate to replace the label
// set on the underlying resource, and returns a DONE Operation. GCP setLabels
// REPLACES the label set, so labels absent from body.Labels are removed.
func (*Handler) applyResourceSetLabels(
	w http.ResponseWriter, r *http.Request, body setLabelsRequest, currentTags map[string]string,
	mutate func(set map[string]string, remove []string) error,
) {
	if !fingerprintMatches(body.LabelFingerprint, labelFingerprintFor(userLabels(currentTags))) {
		writeConditionNotMet(w, "labelFingerprint")
		return
	}

	var remove []string

	for k := range userLabels(currentTags) {
		if _, keep := body.Labels[k]; !keep {
			remove = append(remove, k)
		}
	}

	if err := mutate(body.Labels, remove); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

// setDiskLabels handles POST .../zones/{z}/disks/{disk}/setLabels, replacing the
// disk's user labels under labelFingerprint optimistic-concurrency.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setDiskLabels(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var body setLabelsRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	vol, err := h.gce.FindDiskGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	labeler, ok := h.compute.(computedriver.GCPResourceLabels)
	if !ok {
		writeNotImplemented(w, "disk setLabels")
		return
	}

	h.applyResourceSetLabels(w, r, body, vol.Tags,
		func(set map[string]string, remove []string) error {
			return labeler.SetVolumeLabelsGCP(r.Context(), vol.ID, set, remove)
		})
}

// createSnapshotFromDisk handles POST .../zones/{z}/disks/{disk}/createSnapshot:
// the disk-scoped snapshot verb. The source disk comes from the URL; the body
// carries the new snapshot's name and labels. The snapshot is global and
// appears in snapshots.list/get with its sourceDisk set to the disk's self-link.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) createSnapshotFromDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var req snapshotRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	vol, err := h.gce.FindDiskGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.createSnapshot(w, r, &computedriver.GCPNewSnapshot{
		Name: req.Name, Labels: req.Labels, DiskID: vol.ID,
		SourceDisk: "projects/" + rp.Project + "/zones/" + rp.ScopeName + "/disks/" + rp.ResourceName,
	})
}

// disksScopedList is one zone's bucket in an aggregated disk list.
type disksScopedList struct {
	Disks   []diskResponse     `json:"disks,omitempty"`
	Warning *scopedListWarning `json:"warning,omitempty"`
}

type diskAggregatedListResponse struct {
	Kind          string                     `json:"kind"`
	ID            string                     `json:"id"`
	Items         map[string]disksScopedList `json:"items"`
	NextPageToken string                     `json:"nextPageToken,omitempty"`
	SelfLink      string                     `json:"selfLink"`
}

// aggregatedListDisks handles GET /aggregated/disks, returning every disk
// grouped by its "zones/{zone}" scope.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) aggregatedListDisks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	vols, err := h.compute.DescribeVolumes(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	users := h.diskUsersByName(r.Context(), host, rp.Project)
	all := make([]gcplist.Scoped[diskResponse], 0, len(vols))

	for i := range vols {
		zone := vols[i].AvailabilityZone
		name := tagOr(vols[i].Tags, gcpDiskNameTag, vols[i].ID)
		scope := gcprest.ResourcePath{
			Project: rp.Project, Scope: gcprest.ScopeZones, ScopeName: zone, ResourceName: name,
		}
		all = append(all, gcplist.Scoped[diskResponse]{Scope: "zones/" + zone, Item: toDiskResponse(&vols[i], scope, host, users[name])})
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, func(d diskResponse) string { return d.Name })
	if !ok {
		return
	}

	items := make(map[string]disksScopedList, len(grouped))
	for key, list := range grouped {
		items[key] = disksScopedList{Disks: list}
	}

	gcprest.WriteJSON(w, http.StatusOK, diskAggregatedListResponse{
		Kind:          "compute#diskAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/disks",
		Items:         items,
		NextPageToken: next,
		SelfLink:      strings.TrimSuffix(host, "/") + "/compute/v1/projects/" + rp.Project + "/aggregated/disks",
	})
}

// diskInZone reports whether vol belongs to zone. A disk with no recorded zone
// matches any zone (defensive for driver-created disks).
func diskInZone(vol *computedriver.VolumeInfo, zone string) bool {
	return zone == "" || vol.AvailabilityZone == "" || vol.AvailabilityZone == zone
}

// diskStatusReady is the only status we report; the underlying driver doesn't
// model the GCP-specific CREATING / FAILED / DELETING transitions.
const diskStatusReady = "READY"

// toDiskResponse maps a driver VolumeInfo to GCP REST disk JSON. users is the
// list of instance self-links the disk is attached to (empty when detached).
//
//nolint:gocritic // rp is a request-scoped value
func toDiskResponse(vol *computedriver.VolumeInfo, rp gcprest.ResourcePath, host string, users []string) diskResponse {
	name := tagOr(vol.Tags, gcpDiskNameTag, rp.ResourceName)
	sourceImage := vol.Tags[gcpDiskSourceImageTag]

	// A disk is zonal: its identity (zone, selfLink, type link) derives from the
	// disk's own AvailabilityZone, not the request scope, so a read never
	// mislabels a disk with the zone it was queried under.
	zone := vol.AvailabilityZone
	if zone == "" {
		zone = rp.ScopeName
	}

	resp := diskResponse{
		Kind:              "compute#disk",
		ID:                numericID(vol.ID),
		Name:              name,
		SizeGb:            strconv.Itoa(vol.Size),
		Type:              gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, zone, "diskTypes", vol.VolumeType),
		Status:            diskStatusReady,
		Zone:              host + "/compute/v1/projects/" + rp.Project + "/zones/" + zone,
		SelfLink:          gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, zone, "disks", name),
		SourceImage:       sourceImage,
		Users:             users,
		Labels:            userLabels(vol.Tags),
		LabelFingerprint:  labelFingerprintFor(userLabels(vol.Tags)),
		CreationTimestamp: vol.CreatedAt,
		SourceSnapshot:    vol.Tags[computedriver.GCPDiskSourceSnapshotTag],
		Description:       vol.Tags[computedriver.GCPDiskDescriptionTag],
	}

	if resp.SourceSnapshot != "" {
		resp.SourceSnapshotID = numericID(resp.SourceSnapshot)
	}

	if sourceImage != "" {
		resp.SourceImageID = numericID(sourceImage)
	}

	return resp
}

// diskUsersByName maps each disk name to the self-links of the instances it is
// attached to, derived from the driver volume store's attachment state
// (VolumeInfo.AttachedTo). Since insert and attachDisk both flip the driver
// volume to in-use, this is the single source of truth for a disk's users[],
// consistent with the instance-side disks[] and the in-use delete guard.
func (h *Handler) diskUsersByName(ctx context.Context, host, project string) map[string][]string {
	vols, err := h.compute.DescribeVolumes(ctx, nil)
	if err != nil {
		return nil
	}

	instances, err := h.compute.DescribeInstances(ctx, nil, nil)
	if err != nil {
		return nil
	}

	linkByID := make(map[string]string, len(instances))

	for i := range instances {
		instName := tagOr(instances[i].Tags, gcpNameTag, "")
		zone := tagOr(instances[i].Tags, keyZone, "")
		linkByID[instances[i].ID] = gcprest.SelfLink(host, project, gcprest.ScopeZones, zone, "instances", instName)
	}

	out := make(map[string][]string)

	for i := range vols {
		if vols[i].AttachedTo == "" {
			continue
		}

		link, ok := linkByID[vols[i].AttachedTo]
		if !ok {
			continue
		}

		name := tagOr(vols[i].Tags, gcpDiskNameTag, vols[i].ID)
		out[name] = append(out[name], link)
	}

	return out
}

// lastSegment returns the trailing path segment of a self-link or full URL.
// Disk types arrive as ".../diskTypes/pd-ssd". The driver wants just "pd-ssd".
func lastSegment(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}

	return s
}
