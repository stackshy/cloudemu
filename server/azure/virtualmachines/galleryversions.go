package virtualmachines

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	expandReplicationStatus = "ReplicationStatus"
	replicationCompleted    = "Completed"
	replicationDone         = 100
	defaultOSDiskSizeGB     = 30
	hostCachingReadWrite    = "ReadWrite"
	resourceTypeImages      = "images"
	resourceTypeSnapshots   = "snapshots"
	resourceTypeDisks       = "disks"
	imageNameTag            = "cloudemu:azureImageName"
	snapshotNameTag         = "cloudemu:azureSnapshotName"
	diskNameTag             = "cloudemu:azureDiskName"
	azureRGTag              = "cloudemu:azureRG"
)

type targetRegionWire struct {
	Name                 string `json:"name"`
	RegionalReplicaCount int    `json:"regionalReplicaCount,omitempty"`
	StorageAccountType   string `json:"storageAccountType,omitempty"`
	ExcludeFromLatest    bool   `json:"excludeFromLatest"`
}

type versionPublishingWire struct {
	TargetRegions      []targetRegionWire `json:"targetRegions,omitempty"`
	ReplicaCount       *int               `json:"replicaCount,omitempty"`
	StorageAccountType *string            `json:"storageAccountType,omitempty"`
	ReplicationMode    *string            `json:"replicationMode,omitempty"`
	ExcludeFromLatest  *bool              `json:"excludeFromLatest,omitempty"`
	EndOfLifeDate      *string            `json:"endOfLifeDate,omitempty"`
	PublishedDate      string             `json:"publishedDate,omitempty"`
}

type osDiskImageWire struct {
	SizeInGB    int          `json:"sizeInGB,omitempty"`
	HostCaching string       `json:"hostCaching,omitempty"`
	Source      *subResource `json:"source,omitempty"`
}

type versionStorageWire struct {
	Source      *subResource     `json:"source,omitempty"`
	OSDiskImage *osDiskImageWire `json:"osDiskImage,omitempty"`
}

type versionSafetyWire struct {
	AllowDeletionOfReplicatedLocations *bool `json:"allowDeletionOfReplicatedLocations,omitempty"`
	ReportedForPolicyViolation         bool  `json:"reportedForPolicyViolation"`
}

type versionRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags"`
	Properties struct {
		PublishingProfile *versionPublishingWire `json:"publishingProfile"`
		StorageProfile    *versionStorageWire    `json:"storageProfile"`
		SafetyProfile     *versionSafetyWire     `json:"safetyProfile"`
	} `json:"properties"`
}

type regionalReplication struct {
	Region   string `json:"region"`
	State    string `json:"state"`
	Details  string `json:"details"`
	Progress int    `json:"progress"`
}

type replicationStatusWire struct {
	AggregatedState string                `json:"aggregatedState"`
	Summary         []regionalReplication `json:"summary"`
}

type versionRespProps struct {
	PublishingProfile versionPublishingWire  `json:"publishingProfile"`
	StorageProfile    versionStorageWire     `json:"storageProfile"`
	SafetyProfile     versionSafetyWire      `json:"safetyProfile"`
	ProvisioningState string                 `json:"provisioningState"`
	ReplicationStatus *replicationStatusWire `json:"replicationStatus,omitempty"`
}

type versionResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties versionRespProps  `json:"properties"`
}

// serveGalleryImageVersion handles .../galleries/{g}/images/{i}/versions[/{v}].
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) serveGalleryImageVersion(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureGalleries,
) {
	ctx := r.Context()
	gallery, image, name := rp.ResourceName, rp.SubResourceName, rp.Rest

	switch {
	case name == "" && r.Method == http.MethodGet:
		all, err := store.ListGalleryImageVersions(ctx, rp.Subscription, rp.ResourceGroup, gallery, image)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		writeValueList(w, all, func(v *computedriver.AzureGalleryImageVersion) versionResponse {
			return toVersionResponse(v, false)
		})
	case name == "":
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	case r.Method == http.MethodPut || r.Method == http.MethodPatch:
		h.putGalleryImageVersion(w, r, rp, store)
	case r.Method == http.MethodGet:
		v, err := store.GetGalleryImageVersion(ctx, rp.Subscription, rp.ResourceGroup, gallery, image, name)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		withStatus := strings.EqualFold(r.URL.Query().Get(expandParam), expandReplicationStatus)
		azurearm.WriteJSON(w, http.StatusOK, toVersionResponse(v, withStatus))
	case r.Method == http.MethodDelete:
		writeAsyncDelete(w, r, rp.Subscription,
			store.DeleteGalleryImageVersion(ctx, rp.Subscription, rp.ResourceGroup, gallery, image, name), codeCannotDeleteResource)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putGalleryImageVersion serves PUT (create or replace) and PATCH (publishing
// and safety profile and tags merged onto the stored version). A new
// version's source must exist.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) putGalleryImageVersion(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store computedriver.AzureGalleries,
) {
	var req versionRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	ctx := r.Context()
	gallery, image, name := rp.ResourceName, rp.SubResourceName, rp.Rest
	cur, getErr := store.GetGalleryImageVersion(ctx, rp.Subscription, rp.ResourceGroup, gallery, image, name)

	var v computedriver.AzureGalleryImageVersion

	switch {
	case r.Method == http.MethodPatch && getErr != nil:
		azurearm.WriteCErr(w, getErr)
		return
	case r.Method == http.MethodPatch:
		v = *cur
	case req.Location == "":
		azurearm.WriteError(w, http.StatusBadRequest, codeLocationRequired, msgLocationRequired)
		return
	default:
		v = computedriver.AzureGalleryImageVersion{
			Name: name, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Gallery: gallery, Image: image,
			Location: req.Location,
		}
	}

	req.mergeInto(&v, r.Method == http.MethodPut)

	if getErr != nil {
		if ae := h.resolveVersionSource(ctx, &v); ae != nil {
			azurearm.WriteError(w, ae.status, ae.code, ae.message)
			return
		}
	} else {
		v.OSDiskSizeGB = cur.OSDiskSizeGB
	}

	stored, err := store.PutGalleryImageVersion(ctx, v)
	if err != nil {
		writePutErr(w, err)
		return
	}

	writeAsyncPut(w, r, rp.Subscription, putStatus(getErr != nil), toVersionResponse(stored, false))
}

// mergeInto copies the fields the request carries onto v. A PUT replaces the
// tags and publishing settings; a PATCH keeps what it does not mention.
func (req *versionRequest) mergeInto(v *computedriver.AzureGalleryImageVersion, replace bool) {
	if req.Tags != nil || replace {
		v.Tags = req.Tags
	}

	p := &req.Properties
	if sp := p.StorageProfile; sp != nil {
		v.SourceID, v.OSDiskSourceID = "", ""

		if sp.Source != nil {
			v.SourceID = sp.Source.ID
		}

		if od := sp.OSDiskImage; od != nil {
			v.OSDiskHostCaching = od.HostCaching
			if od.Source != nil {
				v.OSDiskSourceID = od.Source.ID
			}
		}
	}

	if pp := p.PublishingProfile; pp != nil {
		pp.applyTo(v, replace)
	}

	if s := p.SafetyProfile; s != nil && s.AllowDeletionOfReplicatedLocations != nil {
		v.AllowDeletionOfReplicatedLocations = *s.AllowDeletionOfReplicatedLocations
	}
}

func (pp *versionPublishingWire) applyTo(v *computedriver.AzureGalleryImageVersion, replace bool) {
	if pp.TargetRegions != nil || replace {
		v.TargetRegions = make([]computedriver.AzureGalleryTargetRegion, 0, len(pp.TargetRegions))
		for _, tr := range pp.TargetRegions {
			v.TargetRegions = append(v.TargetRegions, computedriver.AzureGalleryTargetRegion{
				Name: tr.Name, RegionalReplicaCount: tr.RegionalReplicaCount,
				StorageAccountType: tr.StorageAccountType, ExcludeFromLatest: tr.ExcludeFromLatest,
			})
		}
	}

	if pp.ReplicaCount != nil {
		v.ReplicaCount = *pp.ReplicaCount
	}

	if pp.StorageAccountType != nil {
		v.StorageAccountType = *pp.StorageAccountType
	}

	if pp.ReplicationMode != nil {
		v.ReplicationMode = *pp.ReplicationMode
	}

	if pp.ExcludeFromLatest != nil {
		v.ExcludeFromLatest = *pp.ExcludeFromLatest
	}

	if pp.EndOfLifeDate != nil {
		v.EndOfLifeDate = *pp.EndOfLifeDate
	}
}

// resolveVersionSource checks that a new version's source exists (a managed
// image, snapshot, managed disk, VM or another image version) and records the
// OS disk size it reports. A missing source id is left to the provider.
func (h *Handler) resolveVersionSource(ctx context.Context, v *computedriver.AzureGalleryImageVersion) *armError {
	src := v.SourceID
	if src == "" {
		src = v.OSDiskSourceID
	}

	v.OSDiskSizeGB = defaultOSDiskSizeGB

	if src == "" {
		return nil
	}

	notFound := &armError{http.StatusBadRequest, codeInvalidParameter,
		"The source resource '" + src + "' of the gallery image version was not found."}

	sp, ok := azurearm.ParsePath(foldIDKeywords(src))
	if !ok || sp.ResourceName == "" || !strings.EqualFold(sp.Provider, providerName) {
		return notFound
	}

	size, found := h.sourceSize(ctx, &sp)
	if !found {
		return notFound
	}

	if size > 0 {
		v.OSDiskSizeGB = size
	}

	return nil
}

// foldIDKeywords lowercases the "subscriptions" and "providers" segments of
// a resource id so a differently-cased id still parses. ARM ids are
// case-insensitive and every later comparison ignores case.
func foldIDKeywords(id string) string {
	parts := strings.Split(id, "/")
	for i, p := range parts {
		if strings.EqualFold(p, "subscriptions") || strings.EqualFold(p, "providers") {
			parts[i] = strings.ToLower(p)
		}
	}

	return strings.Join(parts, "/")
}

// sourceSize looks up a gallery image version source and returns its size in
// GB (0 when the source has none) and whether it exists.
func (h *Handler) sourceSize(ctx context.Context, sp *azurearm.ResourcePath) (int, bool) {
	switch {
	case strings.EqualFold(sp.ResourceType, resourceTypeImages):
		return h.imageSize(ctx, sp)
	case strings.EqualFold(sp.ResourceType, resourceTypeSnapshots):
		return h.snapshotSize(ctx, sp)
	case strings.EqualFold(sp.ResourceType, resourceTypeDisks):
		return h.diskSize(ctx, sp)
	case strings.EqualFold(sp.ResourceType, resourceType):
		vm, err := findByName(ctx, h.compute, sp.ResourceGroup, sp.ResourceName)
		return 0, err == nil && inSubscription(vm.Tags, sp.Subscription)
	case strings.EqualFold(sp.ResourceType, resourceTypeGalleries):
		return h.galleryVersionSize(ctx, sp)
	}

	return 0, false
}

func (h *Handler) imageSize(ctx context.Context, sp *azurearm.ResourcePath) (int, bool) {
	imgs, err := h.compute.DescribeImages(ctx, nil)
	if err != nil {
		return 0, false
	}

	for i := range imgs {
		if taggedAs(imgs[i].Tags, imageNameTag, sp) {
			return 0, true
		}
	}

	return 0, false
}

func (h *Handler) snapshotSize(ctx context.Context, sp *azurearm.ResourcePath) (int, bool) {
	snaps, err := h.compute.DescribeSnapshots(ctx, nil)
	if err != nil {
		return 0, false
	}

	for i := range snaps {
		if taggedAs(snaps[i].Tags, snapshotNameTag, sp) {
			return snaps[i].Size, true
		}
	}

	return 0, false
}

func (h *Handler) diskSize(ctx context.Context, sp *azurearm.ResourcePath) (int, bool) {
	vols, err := h.compute.DescribeVolumes(ctx, nil)
	if err != nil {
		return 0, false
	}

	for i := range vols {
		if taggedAs(vols[i].Tags, diskNameTag, sp) {
			return vols[i].Size, true
		}
	}

	return 0, false
}

// galleryVersionSize resolves a .../galleries/{g}/images/{i}/versions/{v}
// source.
func (h *Handler) galleryVersionSize(ctx context.Context, sp *azurearm.ResourcePath) (int, bool) {
	store, ok := h.compute.(computedriver.AzureGalleries)
	if !ok || !strings.EqualFold(sp.SubResourceAction, subResourceVersions) || sp.Rest == "" {
		return 0, false
	}

	v, err := store.GetGalleryImageVersion(ctx, sp.Subscription, sp.ResourceGroup, sp.ResourceName, sp.SubResourceName, sp.Rest)
	if err != nil {
		return 0, false
	}

	return v.OSDiskSizeGB, true
}

// taggedAs reports whether a compute record's ARM name, resource group and
// subscription tags match the parsed id. ARM ids are case-insensitive.
func taggedAs(tags map[string]string, nameTag string, sp *azurearm.ResourcePath) bool {
	return strings.EqualFold(tags[nameTag], sp.ResourceName) && strings.EqualFold(tags[azureRGTag], sp.ResourceGroup) &&
		inSubscription(tags, sp.Subscription)
}

// inSubscription reports whether a record's subscription tag matches. A record
// with no tag (restored from an older snapshot) matches any subscription.
func inSubscription(tags map[string]string, subscription string) bool {
	sub := tags[subTag]

	return sub == "" || strings.EqualFold(sub, subscription)
}

func toVersionResponse(v *computedriver.AzureGalleryImageVersion, withStatus bool) versionResponse {
	regions := make([]targetRegionWire, 0, len(v.TargetRegions))
	for _, tr := range v.TargetRegions {
		regions = append(regions, targetRegionWire(tr))
	}

	replicaCount, storageType, mode, exclude := v.ReplicaCount, v.StorageAccountType, v.ReplicationMode, v.ExcludeFromLatest

	publishing := versionPublishingWire{
		TargetRegions: regions, ReplicaCount: &replicaCount, StorageAccountType: &storageType,
		ReplicationMode: &mode, ExcludeFromLatest: &exclude, PublishedDate: v.PublishedDate,
	}

	if v.EndOfLifeDate != "" {
		eol := v.EndOfLifeDate
		publishing.EndOfLifeDate = &eol
	}

	caching := v.OSDiskHostCaching
	if caching == "" {
		caching = hostCachingReadWrite
	}

	osDisk := &osDiskImageWire{SizeInGB: v.OSDiskSizeGB, HostCaching: caching}
	if v.OSDiskSourceID != "" {
		osDisk.Source = &subResource{ID: v.OSDiskSourceID}
	}

	storage := versionStorageWire{OSDiskImage: osDisk}
	if v.SourceID != "" {
		storage.Source = &subResource{ID: v.SourceID}
	}

	allowDeletion := v.AllowDeletionOfReplicatedLocations

	props := versionRespProps{
		PublishingProfile: publishing, StorageProfile: storage,
		SafetyProfile:     versionSafetyWire{AllowDeletionOfReplicatedLocations: &allowDeletion},
		ProvisioningState: provisioningSucceeded,
	}

	if withStatus {
		props.ReplicationStatus = replicationStatus(v)
	}

	return versionResponse{
		ID: childID(v.Subscription, v.ResourceGroup, resourceTypeGalleries, v.Gallery,
			subResourceImages, v.Image, subResourceVersions, v.Name),
		Name: v.Name, Type: providerName + "/" + resourceTypeGalleries + "/" + subResourceImages + "/" + subResourceVersions,
		Location: v.Location, Tags: v.Tags, Properties: props,
	}
}

// replicationStatus reports every target region as fully replicated.
func replicationStatus(v *computedriver.AzureGalleryImageVersion) *replicationStatusWire {
	out := &replicationStatusWire{AggregatedState: replicationCompleted, Summary: make([]regionalReplication, 0, len(v.TargetRegions))}
	for _, tr := range v.TargetRegions {
		out.Summary = append(out.Summary, regionalReplication{Region: tr.Name, State: replicationCompleted, Progress: replicationDone})
	}

	return out
}
