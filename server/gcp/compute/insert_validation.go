package compute

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	gcecompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// defaultNetworkName is the network every project has without creating it.
const defaultNetworkName = "default"

// defaultImageSizeGb is the boot disk size of an image whose size is unknown.
const defaultImageSizeGb = 10

// The labels field of an insert or update body and of a setLabels body, as
// errors name it.
const (
	fieldResourceLabels = "resource.labels"
	fieldSetLabels      = "labels"
)

// vpcNameTag mirrors the tag the VPC handler stores a network's name under.
const vpcNameTag = "cloudemu:gcpNetName"

// writeResourceNotFound writes Compute Engine's 404 for a missing resource
// named by its project-relative path.
func writeResourceNotFound(w http.ResponseWriter, path string) {
	gcprest.WriteError(w, http.StatusNotFound, "notFound", "The resource '"+path+"' was not found")
}

func resourceNotFound(path string) error {
	return cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", path)
}

func requiredField(field string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Required field '%s' not specified", field)
}

// checkSnapshotName rejects a missing or malformed name of a new snapshot,
// writing the 400.
func checkSnapshotName(w http.ResponseWriter, name string) bool {
	if name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "snapshot name required")
		return false
	}

	if err := gcecompute.ValidateResourceName(name); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	return true
}

// checkZone rejects a zone that does not exist, writing the 404.
func checkZone(w http.ResponseWriter, project, zone string) bool {
	if zoneKnown(zone) {
		return true
	}

	writeResourceNotFound(w, "projects/"+project+"/zones/"+zone)

	return false
}

// checkRegion rejects a region that does not exist, writing the 404.
func checkRegion(w http.ResponseWriter, project, region string) bool {
	if _, ok := findRegion(region); ok {
		return true
	}

	writeResourceNotFound(w, "projects/"+project+"/regions/"+region)

	return false
}

// validateInsert checks an instances.insert body before anything is created, so
// a rejected request leaves no instance or disk behind.
func (h *Handler) validateInsert(ctx context.Context, req *instanceRequest, project, zone string) error {
	if err := gcecompute.ValidateResourceName(req.Name); err != nil {
		return err
	}

	if err := checkMachineType(req.MachineType, project, zone); err != nil {
		return err
	}

	if err := gcecompute.ValidateLabels(fieldResourceLabels, req.Labels); err != nil {
		return err
	}

	if err := gcecompute.ValidateHostname(req.Hostname); err != nil {
		return err
	}

	if err := gcecompute.ValidateMinCPUPlatform(req.MinCPUPlatform); err != nil {
		return err
	}

	if err := h.checkNetwork(ctx, project, firstNetwork(req.NetworkInterfaces)); err != nil {
		return err
	}

	if err := checkAccessConfigs(req.NetworkInterfaces); err != nil {
		return err
	}

	for i := range req.Disks {
		if err := h.checkInitializeParams(ctx, project, zone, req.Disks[i].InitializeParams); err != nil {
			return err
		}
	}

	return nil
}

// checkAccessConfigs rejects a network interface with more than one access
// config.
func checkAccessConfigs(nics []networkInterface) error {
	for i := range nics {
		if configs := nics[i].AccessConfigs; len(configs) > 1 {
			return tooManyAccessConfigs("resource.networkInterfaces["+strconv.Itoa(i)+"].accessConfigs", configs[1].Name)
		}
	}

	return nil
}

func tooManyAccessConfigs(field, value string) error {
	return invalidField(field, value, "At most one access config currently supported per network interface.")
}

func checkMachineType(machineType, project, zone string) error {
	if machineType == "" {
		return requiredField("resource.machineType")
	}

	name := machineTypeShort(machineType)
	if gcecompute.KnownMachineType(name) {
		return nil
	}

	if problem := gcecompute.CustomMachineTypeProblem(name); problem != "" {
		return invalidField("resource.machineType", name, problem)
	}

	return resourceNotFound("projects/" + project + "/zones/" + zone + "/machineTypes/" + name)
}

// checkNetwork rejects a reference to a network that does not exist. A Shared
// VPC reference is looked up in the project it names.
func (h *Handler) checkNetwork(ctx context.Context, project, network string) error {
	name := lastSegment(network)
	if h.net == nil || network == "" || name == defaultNetworkName {
		return nil
	}

	if owner := projectctx.FromPath(network); owner != "" {
		project = owner
	}

	vpcs, err := h.net.DescribeVPCs(projectctx.WithProject(ctx, project), nil)
	if err != nil {
		return err
	}

	for i := range vpcs {
		if tagOr(vpcs[i].Tags, vpcNameTag, lastSegment(vpcs[i].ID)) == name {
			return nil
		}
	}

	return resourceNotFound("projects/" + project + "/global/networks/" + name)
}

// checkSubnetwork rejects a subnetwork that does not exist, lies outside the
// zone's region or belongs to another network than network. It returns the
// subnetwork's network name.
func (h *Handler) checkSubnetwork(ctx context.Context, project, zone, ref, network string) (string, error) {
	if h.net == nil {
		return "", nil
	}

	region, name := parseSubnetRef(ref, zone)
	project = subnetProject(ref, project)
	path := "projects/" + project + "/regions/" + region + "/subnetworks/" + name

	if region != regionFromZone(zone) {
		return "", invalidField("resource.subnetwork", ref, "The subnetwork must be in the instance's region.")
	}

	subnets, err := h.net.DescribeSubnets(projectctx.WithProject(ctx, project), nil)
	if err != nil {
		return "", err
	}

	found := findSubnet(subnets, region, name)
	if found == nil {
		return "", resourceNotFound(path)
	}

	parent := found.Tags[subnetNetworkTag]
	if network != "" && parent != "" && lastSegment(network) != parent {
		return "", invalidField("resource.subnetwork", ref, "The subnetwork does not belong to the network.")
	}

	return parent, nil
}

// findSubnet returns the subnetwork called name in region, or nil.
func findSubnet(subnets []netdriver.SubnetInfo, region, name string) *netdriver.SubnetInfo {
	for i := range subnets {
		s := &subnets[i]
		if tagOr(s.Tags, subnetNameTag, lastSegment(s.ID)) == name && (s.AvailabilityZone == "" || s.AvailabilityZone == region) {
			return s
		}
	}

	return nil
}

func (h *Handler) checkInitializeParams(ctx context.Context, project, zone string, p *diskInitializeParams) error {
	if p == nil {
		return nil
	}

	if p.DiskName != "" {
		if err := gcecompute.ValidateResourceName(p.DiskName); err != nil {
			return err
		}
	}

	if err := checkDiskType(p.DiskType, project, zone); err != nil {
		return err
	}

	if err := checkInitializeDiskSize(p); err != nil {
		return err
	}

	_, err := h.sourceImageSizeGb(ctx, project, p.SourceImage)

	return err
}

func checkDiskType(diskType, project, zone string) error {
	name := lastSegment(diskType)
	if _, ok := gcecompute.FindDiskType(name); ok {
		return nil
	}

	return resourceNotFound("projects/" + project + "/zones/" + zone + "/diskTypes/" + name)
}

// refScope resolves the project a source reference names, falling back to the
// request's, and returns a context that looks there.
func refScope(ctx context.Context, project, ref string) (scoped context.Context, owner string) {
	if owner := projectctx.FromPath(ref); owner != "" {
		project = owner
	}

	return projectctx.WithProject(ctx, project), project
}

// sourceImageSizeGb returns the disk size of the image ref names, or 0 when it
// is unknown. A missing image of the caller's own project is a 404. A missing
// one of another project is accepted as given, since the public catalog here
// lists only a few of the real ones.
func (h *Handler) sourceImageSizeGb(ctx context.Context, project, ref string) (int, error) {
	if ref == "" {
		return 0, nil
	}

	requestProject := project
	owner := projectctx.FromPath(ref)
	name := lastSegment(ref)
	family := strings.Contains(ref, "images/family/")

	if gcecompute.IsPublicImageProject(owner) {
		img, ok := gcecompute.GetPublicImage(owner, name)
		if family {
			img, ok = gcecompute.PublicImageFromFamily(owner, name)
		}

		if !ok {
			return 0, nil
		}

		return img.DiskSizeGb, nil
	}

	if !strings.Contains(ref, "global/images/") {
		return 0, nil
	}

	ctx, project = refScope(ctx, project, ref)

	size, err := h.ownImageSizeGb(ctx, project, name, family)
	if cerrors.IsNotFound(err) && owner != "" && owner != requestProject {
		return 0, nil
	}

	return size, err
}

func (h *Handler) ownImageSizeGb(ctx context.Context, project, name string, family bool) (int, error) {
	img, err := h.ownImage(ctx, project, name, family)
	if err != nil || img == nil {
		return 0, err
	}

	return atoiOrZero(img.Tags[gcpImageDiskSizeGbTag]), nil
}

// ownImage finds a stored image by name, or the newest one of a family. It
// returns nil when the driver cannot resolve families.
func (h *Handler) ownImage(ctx context.Context, project, name string, family bool) (*computedriver.ImageInfo, error) {
	if family {
		lookup, ok := h.compute.(imageFamilyLookup)
		if !ok {
			return nil, nil
		}

		img, found := lookup.ImageFromFamilyGCP(ctx, name)
		if !found {
			return nil, resourceNotFound("projects/" + project + "/global/images/family/" + name)
		}

		return &img, nil
	}

	img, err := findImageByName(ctx, h.compute, name)
	if cerrors.IsNotFound(err) {
		return nil, resourceNotFound("projects/" + project + "/global/images/" + name)
	}

	return img, err
}
