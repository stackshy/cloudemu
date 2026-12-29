// Package images serves Azure ARM Microsoft.Compute/images requests.
package images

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
	imageStorageType   = "Standard_LRS"
	osStateGeneralized = "Generalized"
	providerName       = "Microsoft.Compute"
	resourceType       = "images"
	armNameTag         = "cloudemu:azureImageName"
	rgTag              = "cloudemu:azureRG"
	subTag             = "cloudemu:azureSub" // the subscription a resource was created in
	sourceVMTag        = "cloudemu:sourceVM"
	osTypeTag          = "cloudemu:osType"
	snapshotSrcTag     = "cloudemu:sourceSnapshot"

	// snapshotARMNameTag mirrors the constant in server/azure/snapshots so a
	// source-snapshot ARM ID can be resolved to its stored snapshot.
	defaultLocation = "eastus"

	// osTypeLinux is reported for a captured VM whose OS type is unknown.
	osTypeLinux = "Linux"

	// defaultOSDiskSizeGB is the OS-disk size we report for a captured image
	// when the source disk size is unknown (Azure's marketplace default).
	defaultOSDiskSizeGB = 30
)

// Handler serves Microsoft.Compute/images requests.
type Handler struct {
	compute computedriver.Compute
}

// New returns an images handler.
func New(c computedriver.Compute) *Handler {
	return &Handler{compute: c}
}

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

	if azurearm.GuardLeaf(w, r, &rp) {
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdate(w, r, rp)
	case http.MethodPatch:
		h.updateTags(w, r, rp)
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

	imgs, err := h.compute.DescribeImages(r.Context(), nil)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]imageResponse, 0, len(imgs))

	for i := range imgs {
		if rp.ResourceGroup != "" && !strings.EqualFold(tagOr(imgs[i].Tags, rgTag, ""), rp.ResourceGroup) {
			continue
		}

		name := tagOr(imgs[i].Tags, armNameTag, imgs[i].Name)
		scope := rp
		scope.ResourceName = name
		out = append(out, toImageResponse(&imgs[i], scope, ""))
	}

	azurearm.WriteJSON(w, http.StatusOK, imageListResponse{Value: out})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) createOrUpdate(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	if rp.ResourceGroup == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "missing resourceGroups segment"))
		return
	}

	var req imageRequest

	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	cfg, err := h.buildImageConfig(r.Context(), rp, &req)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// ARM CreateOrUpdate is idempotent: replace an existing image in place
	// rather than accumulating a duplicate under the same name.
	if existing, findErr := h.find(r.Context(), rp); findErr == nil {
		_ = h.compute.DeregisterImage(opdriver.WithoutSlot(r.Context()), existing.ID)
	}

	img, err := h.compute.CreateImage(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	location := req.Location
	if location == "" {
		location = defaultLocation
	}

	body := toImageResponse(img, rp, location)

	// Azure SDK images poller is finicky about LRO terminal-state detection.
	// Return 200 OK directly (sync semantics) so PollUntilDone resolves on
	// the response body's ProvisioningState alone, no header polling.
	azurearm.WriteJSON(w, http.StatusOK, body)
}

// updateTags applies an ARM PATCH (Images - Update / ImageUpdate): resource-level
// tag PATCH replaces the user tag set wholesale, every other field is preserved,
// and the full image resource is returned in GET shape. A PATCH on a missing
// image is a 404. The cloudemu-internal identity tags are always preserved
// because they are re-asserted from the stored image after the replace.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateTags(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	img, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	updater, ok := h.compute.(computedriver.ImageTagUpdater)
	if !ok {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "image tag update is not supported"))
		return
	}

	var req imageRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	// Resource-level Azure tag PATCH REPLACES the user tag set wholesale, so the
	// new user tags are only those in the body (a tags:{} body wipes them). The
	// cloudemu-internal bookkeeping tags are then re-asserted from the stored
	// image exactly as PUT does: a PATCH must never rewrite the reserved cloudemu:
	// namespace (image name, resource group, source VM, OS type), because those
	// keys carry the image's ARM identity and stay immutable across the update.
	name := tagOr(img.Tags, armNameTag, img.Name)
	tags := mergeTags(
		withoutReservedTags(req.Tags),
		name, tagOr(img.Tags, rgTag, ""), tagOr(img.Tags, subTag, ""),
		tagOr(img.Tags, sourceVMTag, ""), tagOr(img.Tags, osTypeTag, ""),
	)

	if src := tagOr(img.Tags, snapshotSrcTag, ""); src != "" {
		tags[snapshotSrcTag] = src
	}

	updated, err := updater.UpdateImageTags(r.Context(), img.ID, tags)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toImageResponse(updated, rp, req.Location))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) get(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	img, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toImageResponse(img, rp, ""))
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) delete(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath) {
	img, err := h.find(r.Context(), rp)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if err := h.compute.DeregisterImage(r.Context(), img.ID); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeImageAsync(w, r, nil)
}

// named returns the calls that find a disk, snapshot or image by ARM name.
func (h *Handler) named() (computedriver.AzureNamedStorage, error) {
	n, ok := h.compute.(computedriver.AzureNamedStorage)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "images are not supported")
	}

	return n, nil
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) find(ctx context.Context, rp azurearm.ResourcePath) (*computedriver.ImageInfo, error) {
	n, err := h.named()
	if err != nil {
		return nil, err
	}

	return n.FindImage(ctx, rp.ResourceGroup, rp.ResourceName)
}

// buildImageConfig maps an ARM image request to a driver ImageConfig.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) buildImageConfig(ctx context.Context, rp azurearm.ResourcePath, req *imageRequest) (computedriver.ImageConfig, error) {
	named, err := h.named()
	if err != nil {
		return computedriver.ImageConfig{}, err
	}

	src := computedriver.AzureImageSource{
		VirtualMachineID: sourceVMID(req.Properties.SourceVirtualMachine),
		ResourceGroup:    rp.ResourceGroup,
	}

	if d := osDiskOf(req.Properties.StorageProfile); d != nil {
		src.DiskID = managedDiskID(d)
		src.OSType, src.OSState, src.DiskSizeGB = d.OSType, d.OSState, d.DiskSizeGB

		if d.Snapshot != nil {
			src.SnapshotID = d.Snapshot.ID
		}
	}

	cfg, err := named.ImageSource(ctx, src)
	if err != nil {
		return computedriver.ImageConfig{}, err
	}

	var osType string
	if cfg.InstanceID != "" {
		osType = h.sourceOSType(ctx, cfg.InstanceID)
	}

	cfg.Name = rp.ResourceName
	cfg.Tags = mergeTags(req.Tags, rp.ResourceName, rp.ResourceGroup, rp.Subscription, src.VirtualMachineID, osType)

	if cfg.InstanceID == "" && src.SnapshotID != "" {
		cfg.Tags[snapshotSrcTag] = src.SnapshotID
	}

	return cfg, nil
}

func sourceVMID(r *resourceRef) string {
	if r == nil {
		return ""
	}

	return r.ID
}

func osDiskOf(sp *imageRequestStorageProfile) *imageRequestOSDisk {
	if sp == nil {
		return nil
	}

	return sp.OSDisk
}

func managedDiskID(d *imageRequestOSDisk) string {
	if d == nil || d.ManagedDisk == nil {
		return ""
	}

	return d.ManagedDisk.ID
}

// sourceOSType returns the guest OS family of the source VM (driver instance
// id), so the captured image echoes the OS type Azure records on osDisk.
func (h *Handler) sourceOSType(ctx context.Context, instanceID string) string {
	insts, err := h.compute.DescribeInstances(ctx, []string{instanceID}, nil)
	if err != nil || len(insts) == 0 {
		return ""
	}

	return insts[0].OSType
}

//nolint:gocritic // rp is a request-scoped value
func toImageResponse(img *computedriver.ImageInfo, rp azurearm.ResourcePath, location string) imageResponse {
	if location == "" {
		location = defaultLocation
	}

	name := tagOr(img.Tags, armNameTag, img.Name)

	props := imageResponseProps{
		ProvisioningState: "Succeeded",
		StorageProfile:    &imageStorageProfile{OSDisk: osDiskResponse(img)},
	}

	// A disk-sourced image has no sourceVirtualMachine; a VM-captured one echoes
	// the captured VM reference exactly as before (byte-unchanged).
	if img.OSDiskID == "" {
		if src := tagOr(img.Tags, sourceVMTag, ""); src != "" {
			props.SourceVirtualMachine = &resourceRef{ID: src}
		}
	}

	return imageResponse{
		ID:         azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, resourceType, name),
		Name:       name,
		Type:       providerName + "/" + resourceType,
		Location:   location,
		Tags:       stripInternalTags(img.Tags),
		Properties: props,
	}
}

// osDiskResponse builds the image's osDisk echo. A disk-sourced image reports
// its captured managedDisk and disk size; a VM-captured image keeps its prior
// tag-derived shape byte-for-byte.
func osDiskResponse(img *computedriver.ImageInfo) *imageOSDisk {
	if snap := tagOr(img.Tags, snapshotSrcTag, ""); snap != "" {
		return &imageOSDisk{
			OSType:             img.OSType,
			OSState:            img.OSState,
			Snapshot:           &resourceRef{ID: snap},
			DiskSizeGB:         img.DiskSizeGB,
			StorageAccountType: imageStorageType,
		}
	}

	if img.OSDiskID != "" {
		return &imageOSDisk{
			OSType:             img.OSType,
			OSState:            img.OSState,
			ManagedDisk:        &resourceRef{ID: img.OSDiskID},
			DiskSizeGB:         img.DiskSizeGB,
			StorageAccountType: imageStorageType,
		}
	}

	return &imageOSDisk{
		OSType:             tagOr(img.Tags, osTypeTag, osTypeLinux),
		OSState:            osStateGeneralized,
		DiskSizeGB:         defaultOSDiskSizeGB,
		StorageAccountType: imageStorageType,
	}
}

// imgExtraSlots is the headroom for the cloudemu-internal tags mergeTags
// inserts (name, resource group, source VM, OS type).
const imgExtraSlots = 4

func mergeTags(in map[string]string, name, resourceGroup, subscription, sourceVM, osType string) map[string]string {
	out := make(map[string]string, len(in)+imgExtraSlots)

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

	if sourceVM != "" {
		out[sourceVMTag] = sourceVM
	}

	if osType != "" {
		out[osTypeTag] = osType
	}

	return out
}

// reservedTagPrefix is the namespace of the cloudemu-internal bookkeeping tags
// (armNameTag, rgTag, sourceVMTag, osTypeTag). A PATCH caller may not set any tag
// in it: those keys carry the image's ARM identity.
const reservedTagPrefix = "cloudemu:"

// withoutReservedTags drops any cloudemu:-prefixed key from a PATCH-supplied tag
// map so a caller cannot rewrite the image's internal bookkeeping tags.
func withoutReservedTags(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))

	for k, v := range in {
		if strings.HasPrefix(k, reservedTagPrefix) {
			continue
		}

		out[k] = v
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
		if k == armNameTag || k == rgTag || k == subTag || k == sourceVMTag || k == osTypeTag || k == snapshotSrcTag {
			continue
		}

		out[k] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// writeImageAsync answers 202 with the poll URLs of the operation, and body when
// it is not nil.
func writeImageAsync(w http.ResponseWriter, r *http.Request, body any) {
	azurearm.AcceptAsync(w, r)

	if body != nil {
		azurearm.WriteJSON(w, http.StatusAccepted, body)
		return
	}

	w.WriteHeader(http.StatusAccepted)
}
