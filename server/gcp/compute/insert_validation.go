package compute

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// defaultImageSizeGb is the boot disk size of an image whose size is unknown.
const defaultImageSizeGb = 10

// writeResourceNotFound writes Compute Engine's 404 for a missing resource
// named by its project-relative path.
func writeResourceNotFound(w http.ResponseWriter, path string) {
	gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "The resource '"+path+"' was not found"))
}

func resourceNotFound(path string) error {
	return cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", path)
}

func requiredField(field string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Required field '%s' not specified", field)
}

// checkZone rejects a zone that does not exist, writing the 404.
func checkZone(w http.ResponseWriter, project, zone string) bool {
	if zoneKnown(zone) {
		return true
	}

	writeResourceNotFound(w, "projects/"+project+"/zones/"+zone)

	return false
}

// validateInsert checks an instances.insert body before anything is created, so
// a rejected request leaves no instance or disk behind.
func (h *Handler) validateInsert(ctx context.Context, req *instanceRequest, project, zone string) error {
	if err := computedriver.ValidateGCPResourceName(req.Name); err != nil {
		return err
	}

	if err := checkMachineType(req.MachineType, project, zone); err != nil {
		return err
	}

	if err := computedriver.ValidateGCPLabelCount(len(req.Labels)); err != nil {
		return err
	}

	if err := computedriver.ValidateGCPHostname(req.Hostname); err != nil {
		return err
	}

	if err := computedriver.ValidateGCPMinCPUPlatform(req.MinCPUPlatform); err != nil {
		return err
	}

	for i := range req.Disks {
		if err := h.checkInitializeParams(ctx, project, zone, req.Disks[i].InitializeParams); err != nil {
			return err
		}
	}

	return nil
}

func checkMachineType(machineType, project, zone string) error {
	if machineType == "" {
		return requiredField("resource.machineType")
	}

	if name := machineTypeShort(machineType); !computedriver.KnownGCPMachineType(name) {
		return resourceNotFound("projects/" + project + "/zones/" + zone + "/machineTypes/" + name)
	}

	return nil
}

func (h *Handler) checkInitializeParams(ctx context.Context, project, zone string, p *diskInitializeParams) error {
	if p == nil {
		return nil
	}

	if p.DiskName != "" {
		if err := computedriver.ValidateGCPResourceName(p.DiskName); err != nil {
			return err
		}
	}

	if err := checkDiskType(p.DiskType, project, zone); err != nil {
		return err
	}

	_, err := h.sourceImageSizeGb(ctx, project, p.SourceImage)

	return err
}

func checkDiskType(diskType, project, zone string) error {
	name := lastSegment(diskType)
	if _, ok := computedriver.FindGCPDiskType(name); ok {
		return nil
	}

	return resourceNotFound("projects/" + project + "/zones/" + zone + "/diskTypes/" + name)
}

// refScope resolves the project a source reference names, falling back to the
// request's, and returns a context that looks there.
func refScope(ctx context.Context, project, ref string) (scoped context.Context, owner string) {
	if owner := scope.FromPath(ref); owner != "" {
		project = owner
	}

	return scope.WithProject(ctx, project), project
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
	owner := scope.FromPath(ref)
	name := lastSegment(ref)
	family := strings.Contains(ref, "images/family/")

	if computedriver.IsGCPPublicImageProject(owner) {
		img, ok := computedriver.GetGCPPublicImage(owner, name)
		if family {
			img, ok = computedriver.GCPPublicImageFromFamily(owner, name)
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
	if family {
		lookup, ok := h.compute.(computedriver.GCPImages)
		if !ok {
			return 0, nil
		}

		img, err := lookup.ImageFromFamilyGCP(ctx, name)
		if cerrors.IsNotFound(err) {
			return 0, resourceNotFound("projects/" + project + "/global/images/family/" + name)
		}

		if err != nil {
			return 0, err
		}

		return atoiOrZero(img.Tags[gcpImageDiskSizeGbTag]), nil
	}

	img, err := findImageByName(ctx, h.compute, name)
	if cerrors.IsNotFound(err) {
		return 0, resourceNotFound("projects/" + project + "/global/images/" + name)
	}

	if err != nil {
		return 0, err
	}

	return atoiOrZero(img.Tags[gcpImageDiskSizeGbTag]), nil
}
