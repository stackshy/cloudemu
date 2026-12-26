package compute

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpDiskNameTag is the tag key used to round-trip the GCP disk name through
// the underlying compute driver, since the driver indexes by its own ID.
const gcpDiskNameTag = "cloudemu:gcpDiskName"

// gcpDiskSourceImageTag round-trips the sourceImage URL the caller created the
// disk from, so a read echoes it (real GCP retains sourceImage/sourceImageId).
const gcpDiskSourceImageTag = "cloudemu:gcpDiskSourceImage"

// diskRequest mirrors the subset of GCP compute#disk we accept on insert.
type diskRequest struct {
	Name        string            `json:"name"`
	SizeGb      *flexInt          `json:"sizeGb,omitempty"`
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
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "disks must be created in a zone")
		return
	}

	var req diskRequest

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if !checkZone(w, rp.Project, rp.ScopeName) {
		return
	}

	if req.Name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "disk name required")
		return
	}

	if _, err := findDiskByName(r.Context(), h.compute, req.Name, rp.ScopeName); conflictIfExists(w, err, "disk "+req.Name+" already exists") {
		return
	}

	size, err := h.newDiskSizeGb(r.Context(), &req, rp.Project, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	tags := mergeDiskTags(req.Labels, req.Name, req.SourceImage)
	putIfSet(tags, gcpDiskSourceImageIDTag, h.sourceImageID(r.Context(), rp.Project, req.SourceImage))
	putIfSet(tags, gcpDiskSourceSnapshotTag, req.SourceSnapshot)
	putIfSet(tags, gcpDiskSourceSnapshotIDTag, h.sourceSnapshotID(r.Context(), rp.Project, req.SourceSnapshot))
	putIfSet(tags, gcpDiskDescriptionTag, req.Description)

	cfg := computedriver.VolumeConfig{
		Size:             size,
		VolumeType:       lastSegment(req.Type),
		AvailabilityZone: rp.ScopeName,
		Tags:             tags,
	}

	_, err = h.compute.CreateVolume(r.Context(), cfg)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName,
		"disks", req.Name, "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getDisk(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	vol, err := findDiskByName(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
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
	if !checkZone(w, rp.Project, rp.ScopeName) {
		return
	}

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
	vol, err := findDiskByName(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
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
		gcprest.WriteError(w, http.StatusBadRequest, "resourceInUseByAnotherResource",
			"The disk resource '"+diskLink+"' is already being used by '"+users[rp.ResourceName][0]+"'")

		return
	}

	if err := h.compute.DeleteVolume(r.Context(), vol.ID); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.dropPolicy(rp)

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName,
		"disks", rp.ResourceName, "delete")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// diskResizeRequest is the compute#disksResizeRequest body. sizeGb arrives as a
// quoted string from the typed clients and as a bare number from the Terraform
// provider, so flexInt accepts either.
type diskResizeRequest struct {
	SizeGb flexInt `json:"sizeGb,omitempty"`
}

// volumeResizer is the GCP-local grow-a-disk capability the GCE Mock implements;
// reached via a type assertion so the shared compute driver stays unchanged.
type volumeResizer interface {
	ResizeVolumeGCP(volumeID string, sizeGb int) error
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

	vol, err := findDiskByName(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	newSize := int(req.SizeGb)
	if newSize < vol.Size {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "disk size cannot be reduced")
		return
	}

	if err := gcecompute.ValidateDiskSize("sizeGb", vol.VolumeType, newSize); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	resizer, ok := h.compute.(volumeResizer)
	if !ok {
		writeNotImplemented(w, "disk resize")
		return
	}

	if err := resizer.ResizeVolumeGCP(vol.ID, newSize); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName,
		"disks", rp.ResourceName, "resize")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// resourceLabelMutator is the GCP-local capability the GCE Mock implements to
// replace user labels on disks, images, and snapshots (the setLabels verb).
// Reached via a type assertion so the shared compute driver stays unchanged.
type resourceLabelMutator interface {
	SetVolumeLabelsGCP(id string, set map[string]string, remove []string) error
	SetImageLabelsGCP(id string, set map[string]string, remove []string) error
	SetSnapshotLabelsGCP(id string, set map[string]string, remove []string) error
}

// applyResourceSetLabels enforces the labelFingerprint optimistic-concurrency
// check (a stale/mismatched fingerprint → 412 conditionNotMet), computes which
// existing user labels the new set drops, invokes mutate to replace the label
// set on the underlying resource, and returns a DONE Operation. GCP setLabels
// REPLACES the label set, so labels absent from body.Labels are removed.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) applyResourceSetLabels(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	body setLabelsRequest, currentTags map[string]string, resourceType string,
	mutate func(set map[string]string, remove []string) error,
) {
	if err := gcecompute.ValidateLabels(fieldSetLabels, body.Labels); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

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

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName,
		resourceType, rp.ResourceName, "setLabels")

	gcprest.WriteJSON(w, http.StatusOK, op)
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

	vol, err := findDiskByName(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	labeler, ok := h.compute.(resourceLabelMutator)
	if !ok {
		writeNotImplemented(w, "disk setLabels")
		return
	}

	h.applyResourceSetLabels(w, r, rp, body, vol.Tags, resourceDisks,
		func(set map[string]string, remove []string) error {
			return labeler.SetVolumeLabelsGCP(vol.ID, set, remove)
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

	if req.Name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "snapshot name required")
		return
	}

	vol, err := findDiskByName(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := gcecompute.ValidateLabels(fieldResourceLabels, req.Labels); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if _, err := findSnapshotByName(r.Context(), h.compute, req.Name); conflictIfExists(w, err, "snapshot "+req.Name+" already exists") {
		return
	}

	sourceDisk := "projects/" + rp.Project + "/zones/" + rp.ScopeName + "/disks/" + rp.ResourceName

	cfg := computedriver.SnapshotConfig{
		VolumeID:    vol.ID,
		Description: req.Name,
		Tags:        mergeSnapshotTags(req.Labels, req.Name, sourceDisk),
	}

	if _, err := h.compute.CreateSnapshot(r.Context(), cfg); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDone(hostFromRequest(r), rp.Project, gcprest.ScopeZones, rp.ScopeName,
		"disks", rp.ResourceName, "createSnapshot")

	gcprest.WriteJSON(w, http.StatusOK, op)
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

// findDiskByName looks up a disk by GCP name, scoped to zone. GCP disks are
// zonal and unique per-zone, so the same name in a different zone is a distinct
// disk. A disk with no recorded zone (created directly through the driver)
// matches any zone so non-wire callers stay visible.
func findDiskByName(
	ctx context.Context, c computedriver.Compute, name, zone string,
) (*computedriver.VolumeInfo, error) {
	vols, err := c.DescribeVolumes(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range vols {
		if tagOr(vols[i].Tags, gcpDiskNameTag, "") != name {
			continue
		}

		if diskInZone(&vols[i], zone) {
			return &vols[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "disk %s not found", name)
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
	sourceSnapshot := vol.Tags[gcpDiskSourceSnapshotTag]

	// A disk is zonal: its identity (zone, selfLink, type link) derives from the
	// disk's own AvailabilityZone, not the request scope, so a read never
	// mislabels a disk with the zone it was queried under.
	zone := vol.AvailabilityZone
	if zone == "" {
		zone = rp.ScopeName
	}

	return diskResponse{
		Kind:              "compute#disk",
		ID:                numericID(vol.ID),
		Name:              name,
		SizeGb:            strconv.Itoa(vol.Size),
		Type:              gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, zone, "diskTypes", defaultDiskType(vol.VolumeType)),
		Status:            diskStatusReady,
		Zone:              host + "/compute/v1/projects/" + rp.Project + "/zones/" + zone,
		SelfLink:          gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, zone, "disks", name),
		SourceImage:       sourceImage,
		SourceImageID:     recordedSourceID(vol.Tags, gcpDiskSourceImageIDTag, sourceImage),
		Users:             users,
		Labels:            userLabels(vol.Tags),
		LabelFingerprint:  labelFingerprintFor(userLabels(vol.Tags)),
		CreationTimestamp: vol.CreatedAt,
		SourceSnapshot:    sourceSnapshot,
		SourceSnapshotID:  recordedSourceID(vol.Tags, gcpDiskSourceSnapshotIDTag, sourceSnapshot),
		Description:       vol.Tags[gcpDiskDescriptionTag],
	}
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

func defaultDiskType(vt string) string {
	if vt == "" {
		return "pd-standard"
	}

	return vt
}

func mergeDiskTags(in map[string]string, name, sourceImage string) map[string]string {
	out := make(map[string]string, len(in)+internalTagCap)

	for k, v := range in {
		out[k] = v
	}

	out[gcpDiskNameTag] = name

	if sourceImage != "" {
		out[gcpDiskSourceImageTag] = canonicalSourceImage(sourceImage)
	}

	return out
}

// canonicalSourceImage resolves a public image reference (by name or by
// family) to the image's full URL, the form real GCE stores as a disk's
// sourceImage. Terraform's image diff suppression matches a configured
// "debian-cloud/debian-12" only against that form. Any other reference is
// kept as given.
func canonicalSourceImage(ref string) string {
	project := projectctx.FromPath(ref)
	if !gcecompute.IsPublicImageProject(project) {
		return ref
	}

	img, ok := gcecompute.GetPublicImage(project, lastSegment(ref))
	if strings.Contains(ref, "/global/images/family/") {
		img, ok = gcecompute.PublicImageFromFamily(project, lastSegment(ref))
	}

	if !ok {
		return ref
	}

	return "https://www.googleapis.com/compute/v1/projects/" + project + "/global/images/" + img.Name
}

// conflictIfExists writes a 409 alreadyExists (or the underlying error) and
// returns true when a name-existence probe found the resource or errored; it
// returns false, letting the caller proceed, only when findErr is NotFound.
func conflictIfExists(w http.ResponseWriter, findErr error, msg string) bool {
	switch {
	case findErr == nil:
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists", msg)
		return true
	case !cerrors.IsNotFound(findErr):
		gcprest.WriteCErr(w, findErr)
		return true
	default:
		return false
	}
}

// lastSegment returns the trailing path segment of a self-link or full URL.
// Disk types arrive as ".../diskTypes/pd-ssd". The driver wants just "pd-ssd".
func lastSegment(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}

	return s
}
