package virtualmachines

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const (
	expandReplicationStatus = "ReplicationStatus"
	replicationCompleted    = "Completed"
	replicationDone         = 100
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
func serveGalleryImageVersion(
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
		putGalleryImageVersion(w, r, rp, store)
	case r.Method == http.MethodGet:
		v, err := store.GetGalleryImageVersion(ctx, rp.Subscription, rp.ResourceGroup, gallery, image, name)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		withStatus := strings.EqualFold(r.URL.Query().Get(expandParam), expandReplicationStatus)
		azurearm.WriteJSON(w, http.StatusOK, toVersionResponse(v, withStatus))
	case r.Method == http.MethodDelete:
		writeAsyncDelete(w, r, store.DeleteGalleryImageVersion(ctx, rp.Subscription, rp.ResourceGroup, gallery, image, name),
			codeCannotDeleteResource)
	default:
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
	}
}

// putGalleryImageVersion serves PUT (create or replace) and PATCH (publishing
// and safety profile and tags merged onto the stored version). A new
// version's source must exist.
//
//nolint:gocritic // rp is a request-scoped value
func putGalleryImageVersion(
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
	default:
		v = computedriver.AzureGalleryImageVersion{
			Name: name, Subscription: rp.Subscription, ResourceGroup: rp.ResourceGroup, Gallery: gallery, Image: image,
			Location: req.Location,
		}
	}

	req.mergeInto(&v, r.Method == http.MethodPut)

	stored, err := store.PutGalleryImageVersion(ctx, v)
	if err != nil {
		writePutErr(w, err)
		return
	}

	writeAsyncPut(w, r, putStatus(getErr != nil), toVersionResponse(stored, false))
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

	osDisk := &osDiskImageWire{SizeInGB: v.OSDiskSizeGB, HostCaching: v.OSDiskHostCaching}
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
