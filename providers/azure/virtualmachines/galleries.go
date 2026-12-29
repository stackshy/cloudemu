package virtualmachines

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var _ driver.AzureGalleries = (*Mock)(nil)

// Gallery defaults and the values real Azure accepts.
const (
	maxGalleryNameLen      = 80
	galleryPermPrivate     = "Private"
	galleryPermGroups      = "Groups"
	galleryPermCommunity   = "Community"
	osTypeWindows          = "Windows"
	osTypeLinux            = "Linux"
	osStateGeneralized     = "Generalized"
	osStateSpecialized     = "Specialized"
	hyperVGenV1            = "V1"
	hyperVGenV2            = "V2"
	archX64                = "x64"
	archArm64              = "Arm64"
	defaultStorageAccount  = "Standard_LRS"
	replicationModeFull    = "Full"
	replicationModeShallow = "Shallow"
	defaultReplicaCount    = 1
	versionParts           = 3
	errNestedResources     = "Can not delete resource before nested resources are deleted."
)

func cloneGallery(in *driver.AzureGallery) driver.AzureGallery {
	out := *in
	out.Tags = maps.Clone(in.Tags)

	if in.SoftDeleteEnabled != nil {
		v := *in.SoftDeleteEnabled
		out.SoftDeleteEnabled = &v
	}

	return out
}

func cloneGalleryImage(in *driver.AzureGalleryImage) driver.AzureGalleryImage {
	out := *in
	out.Tags = maps.Clone(in.Tags)
	out.Properties = maps.Clone(in.Properties)

	return out
}

func cloneGalleryImageVersion(in *driver.AzureGalleryImageVersion) driver.AzureGalleryImageVersion {
	out := *in
	out.Tags = maps.Clone(in.Tags)
	out.TargetRegions = slices.Clone(in.TargetRegions)

	return out
}

// validGalleryName reports whether name is a valid gallery name: letters,
// digits, periods and underscores, starting and ending with a letter or digit.
func validGalleryName(name string) bool { return validNestedName(name, "._") }

// validGalleryImageName reports whether name is a valid image definition
// name: the gallery rules plus hyphens.
func validGalleryImageName(name string) bool { return validNestedName(name, "._-") }

// validNestedName reports whether name is 1 to 80 characters of letters,
// digits and the given punctuation, starting and ending with a letter or digit.
func validNestedName(name, punct string) bool {
	if name == "" || len(name) > maxGalleryNameLen {
		return false
	}

	nameRune := func(r rune) bool { return isASCIIAlnum(r) || strings.ContainsRune(punct, r) }

	return allRunes(name, nameRune) && isASCIIAlnum(rune(name[0])) && isASCIIAlnum(rune(name[len(name)-1]))
}

// PutGallery creates or replaces a gallery.
//
//cloudemu:operation arm
//nolint:gocritic // gallery mirrors the interface's by-value request payload.
func (m *Mock) PutGallery(_ context.Context, gallery driver.AzureGallery) (*driver.AzureGallery, error) {
	if err := requireLocation(gallery.Location); err != nil {
		return nil, err
	}

	if !validGalleryName(gallery.Name) {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"The gallery name '%s' is not valid. It can contain only letters, digits, periods and underscores, "+
				"must start and end with a letter or digit, and can be at most %d characters long.", gallery.Name, maxGalleryNameLen)
	}

	switch gallery.SharingPermission {
	case "", galleryPermPrivate, galleryPermGroups, galleryPermCommunity:
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"The sharingProfile permissions value '%s' is not valid.", gallery.SharingPermission)
	}

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	stored := cloneGallery(&gallery)
	m.galleries.Set(scopedKey(gallery.Subscription, gallery.ResourceGroup, gallery.Name), &stored)

	out := cloneGallery(&stored)

	return &out, nil
}

// GetGallery returns one gallery.
func (m *Mock) GetGallery(_ context.Context, subscription, resourceGroup, name string) (*driver.AzureGallery, error) {
	g, ok := m.galleries.Get(scopedKey(subscription, resourceGroup, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/galleries/%s' under resource group '%s' was not found.", name, resourceGroup)
	}

	out := cloneGallery(g)

	return &out, nil
}

// ListGalleries lists the galleries of a subscription, optionally narrowed to
// one resource group.
func (m *Mock) ListGalleries(_ context.Context, subscription, resourceGroup string) ([]driver.AzureGallery, error) {
	return sortedClones(m.galleries.All(), cloneGallery, func(g *driver.AzureGallery) bool {
		return inScope(g.Subscription, g.ResourceGroup, subscription, resourceGroup)
	}), nil
}

// DeleteGallery removes a gallery that has no image definitions.
//
//cloudemu:operation arm
func (m *Mock) DeleteGallery(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/galleries", name)

	key := scopedKey(subscription, resourceGroup, name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if _, ok := m.galleries.Get(key); !ok {
		return cerrors.Newf(cerrors.NotFound, "gallery %q not found", name)
	}

	if len(m.galleryImagesOf(subscription, resourceGroup, name)) > 0 {
		return cerrors.New(cerrors.FailedPrecondition, errNestedResources)
	}

	m.galleries.Delete(key)

	return nil
}

func (m *Mock) galleryImagesOf(subscription, resourceGroup, gallery string) []driver.AzureGalleryImage {
	return sortedClones(m.galleryImages.All(), cloneGalleryImage, func(i *driver.AzureGalleryImage) bool {
		return inScope(i.Subscription, i.ResourceGroup, subscription, resourceGroup) && strings.EqualFold(i.Gallery, gallery)
	})
}

func (m *Mock) galleryImageVersionsOf(subscription, resourceGroup, gallery, image string) []driver.AzureGalleryImageVersion {
	return sortedClones(m.galleryImageVersions.All(), cloneGalleryImageVersion, func(v *driver.AzureGalleryImageVersion) bool {
		return inScope(v.Subscription, v.ResourceGroup, subscription, resourceGroup) &&
			strings.EqualFold(v.Gallery, gallery) && strings.EqualFold(v.Image, image)
	})
}

// PutGalleryImage creates or replaces an image definition in an existing
// gallery.
//
//cloudemu:operation arm
//nolint:gocritic // image mirrors the interface's by-value request payload.
func (m *Mock) PutGalleryImage(_ context.Context, image driver.AzureGalleryImage) (*driver.AzureGalleryImage, error) {
	if err := requireLocation(image.Location); err != nil {
		return nil, err
	}

	if !validGalleryImageName(image.Name) {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"The gallery image name '%s' is not valid. It can contain only letters, digits, hyphens, periods and "+
				"underscores, must start and end with a letter or digit, and can be at most %d characters long.",
			image.Name, maxGalleryNameLen)
	}

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	gallery, ok := m.galleries.Get(scopedKey(image.Subscription, image.ResourceGroup, image.Gallery))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The parent resource 'Microsoft.Compute/galleries/%s' under resource group '%s' was not found.",
			image.Gallery, image.ResourceGroup)
	}

	if err := validateGalleryImage(&image, gallery); err != nil {
		return nil, err
	}

	key := childKey(image.Subscription, image.ResourceGroup, image.Gallery, image.Name)

	if cur, exists := m.galleryImages.Get(key); exists {
		if err := checkGalleryImageImmutables(cur, &image); err != nil {
			return nil, err
		}
	}

	for _, other := range m.galleryImagesOf(image.Subscription, image.ResourceGroup, image.Gallery) {
		if !strings.EqualFold(other.Name, image.Name) && sameIdentifier(&other, &image) {
			return nil, cerrors.Newf(cerrors.AlreadyExists,
				"Gallery image definition '%s' already uses publisher '%s', offer '%s' and sku '%s' in gallery '%s'.",
				other.Name, image.Publisher, image.Offer, image.SKU, image.Gallery)
		}
	}

	stored := cloneGalleryImage(&image)
	m.galleryImages.Set(key, &stored)

	out := cloneGalleryImage(&stored)

	return &out, nil
}

func sameIdentifier(a, b *driver.AzureGalleryImage) bool {
	return strings.EqualFold(a.Publisher, b.Publisher) && strings.EqualFold(a.Offer, b.Offer) &&
		strings.EqualFold(a.SKU, b.SKU)
}

// validateGalleryImage checks an image definition and fills its defaults.
func validateGalleryImage(image *driver.AzureGalleryImage, gallery *driver.AzureGallery) error {
	if image.Location != "" && !sameLocation(image.Location, gallery.Location) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The gallery image location '%s' must match the gallery location '%s'.", image.Location, gallery.Location)
	}

	image.Location = gallery.Location

	if image.Publisher == "" || image.Offer == "" || image.SKU == "" {
		return cerrors.New(cerrors.InvalidArgument,
			"Required parameter 'identifier' is missing a value: publisher, offer and sku are all required.")
	}

	if err := oneOf("osType", &image.OSType, "", osTypeWindows, osTypeLinux); err != nil {
		return err
	}

	if err := oneOf("osState", &image.OSState, "", osStateGeneralized, osStateSpecialized); err != nil {
		return err
	}

	if err := oneOf("hyperVGeneration", &image.HyperVGeneration, hyperVGenV1, hyperVGenV1, hyperVGenV2); err != nil {
		return err
	}

	return oneOf("architecture", &image.Architecture, archX64, archX64, archArm64)
}

// oneOf canonicalizes *v to the matching allowed value (case-insensitive).
// An empty *v takes def; with no default an empty value is a missing required
// parameter.
func oneOf(param string, v *string, def string, allowed ...string) error {
	if *v == "" {
		if def == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "Required parameter '%s' is missing (null).", param)
		}

		*v = def

		return nil
	}

	for _, a := range allowed {
		if strings.EqualFold(*v, a) {
			*v = a
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument, "The value '%s' of parameter '%s' is not valid. Allowed values are %s.",
		*v, param, strings.Join(allowed, ", "))
}

func checkGalleryImageImmutables(cur, next *driver.AzureGalleryImage) error {
	changes := []struct {
		name     string
		old, new string
	}{
		{"osType", cur.OSType, next.OSType},
		{"osState", cur.OSState, next.OSState},
		{"identifier.publisher", cur.Publisher, next.Publisher},
		{"identifier.offer", cur.Offer, next.Offer},
		{"identifier.sku", cur.SKU, next.SKU},
		{"hyperVGeneration", cur.HyperVGeneration, next.HyperVGeneration},
		{"architecture", cur.Architecture, next.Architecture},
	}

	for _, c := range changes {
		if !strings.EqualFold(c.old, c.new) {
			return cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, c.name)
		}
	}

	return nil
}

// GetGalleryImage returns one image definition.
func (m *Mock) GetGalleryImage(
	_ context.Context, subscription, resourceGroup, gallery, name string,
) (*driver.AzureGalleryImage, error) {
	img, ok := m.galleryImages.Get(childKey(subscription, resourceGroup, gallery, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/galleries/%s/images/%s' under resource group '%s' was not found.",
			gallery, name, resourceGroup)
	}

	out := cloneGalleryImage(img)

	return &out, nil
}

// ListGalleryImages lists the image definitions of a gallery, which must
// exist.
func (m *Mock) ListGalleryImages(
	ctx context.Context, subscription, resourceGroup, gallery string,
) ([]driver.AzureGalleryImage, error) {
	if _, err := m.GetGallery(ctx, subscription, resourceGroup, gallery); err != nil {
		return nil, err
	}

	return m.galleryImagesOf(subscription, resourceGroup, gallery), nil
}

// DeleteGalleryImage removes an image definition that has no versions.
//
//cloudemu:operation arm
func (m *Mock) DeleteGalleryImage(ctx context.Context, subscription, resourceGroup, gallery, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/galleries/images", gallery, name)

	key := childKey(subscription, resourceGroup, gallery, name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if _, ok := m.galleryImages.Get(key); !ok {
		return cerrors.Newf(cerrors.NotFound, "gallery image %q not found", name)
	}

	if len(m.galleryImageVersionsOf(subscription, resourceGroup, gallery, name)) > 0 {
		return cerrors.New(cerrors.FailedPrecondition, errNestedResources)
	}

	m.galleryImages.Delete(key)

	return nil
}

// validVersionName reports whether name is Major.Minor.Patch with each part a
// 32-bit integer.
func validVersionName(name string) bool {
	parts := strings.Split(name, ".")
	if len(parts) != versionParts {
		return false
	}

	for _, p := range parts {
		if p == "" || strings.ContainsFunc(p, func(r rune) bool { return r < '0' || r > '9' }) {
			return false
		}

		if _, err := strconv.ParseInt(p, 10, 32); err != nil {
			return false
		}
	}

	return true
}

// PutGalleryImageVersion creates or replaces an image version under an
// existing image definition. Its source cannot change after creation.
//
//cloudemu:operation arm
//nolint:gocritic // version mirrors the interface's by-value request payload.
func (m *Mock) PutGalleryImageVersion(
	ctx context.Context, version driver.AzureGalleryImageVersion,
) (*driver.AzureGalleryImageVersion, error) {
	if err := requireLocation(version.Location); err != nil {
		return nil, err
	}

	key := childKey(version.Subscription, version.ResourceGroup, version.Gallery+"/"+version.Image, version.Name)

	// Only a new version needs its source: Azure copies the data at creation.
	if !m.galleryImageVersions.Has(key) {
		if err := m.resolveVersionSource(ctx, &version); err != nil {
			return nil, err
		}
	}

	if !validVersionName(version.Name) {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"The gallery image version name '%s' is not valid. It must be in the format Major.Minor.Patch "+
				"with each part a 32-bit integer.", version.Name)
	}

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	image, ok := m.galleryImages.Get(childKey(version.Subscription, version.ResourceGroup, version.Gallery, version.Image))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The parent resource 'Microsoft.Compute/galleries/%s/images/%s' under resource group '%s' was not found.",
			version.Gallery, version.Image, version.ResourceGroup)
	}

	cur, exists := m.galleryImageVersions.Get(key)

	if exists {
		if err := keepVersionSource(cur, &version); err != nil {
			return nil, err
		}

		version.PublishedDate, version.OSDiskSizeGB = cur.PublishedDate, cur.OSDiskSizeGB
	} else {
		version.PublishedDate = m.opts.Clock.Now().UTC().Format(armTimeLayout)
	}

	if err := m.validateImageVersion(&version, image); err != nil {
		return nil, err
	}

	stored := cloneGalleryImageVersion(&version)
	m.galleryImageVersions.Set(key, &stored)

	out := cloneGalleryImageVersion(&stored)

	return &out, nil
}

// keepVersionSource carries the stored source onto a replace that names none
// (clients such as az send the storage profile back without its read-only
// source), and rejects a replace that names a different one.
func keepVersionSource(cur, next *driver.AzureGalleryImageVersion) error {
	if next.SourceID == "" && next.OSDiskSourceID == "" {
		next.SourceID, next.OSDiskSourceID = cur.SourceID, cur.OSDiskSourceID
	}

	if next.OSDiskHostCaching == "" {
		next.OSDiskHostCaching = cur.OSDiskHostCaching
	}

	if !strings.EqualFold(cur.SourceID, next.SourceID) || !strings.EqualFold(cur.OSDiskSourceID, next.OSDiskSourceID) {
		return cerrors.Newf(cerrors.InvalidArgument, errPropertyChangeNotAllowed, "storageProfile")
	}

	return nil
}

// validateImageVersion checks a version against its definition and fills the
// publishing defaults.
func (*Mock) validateImageVersion(version *driver.AzureGalleryImageVersion, image *driver.AzureGalleryImage) error {
	if version.Location != "" && !sameLocation(version.Location, image.Location) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The gallery image version location '%s' must match the gallery location '%s'.", version.Location, image.Location)
	}

	version.Location = image.Location
	version.OSDiskHostCaching = cmp.Or(version.OSDiskHostCaching, hostCachingDefault)

	if version.SourceID == "" && version.OSDiskSourceID == "" {
		return cerrors.New(cerrors.InvalidArgument,
			"Required parameter 'storageProfile.source.id' or 'storageProfile.osDiskImage.source.id' is missing (null).")
	}

	return fillVersionPublishing(version, image.Location)
}

// fillVersionPublishing validates the publishing profile and fills its
// defaults, target regions included.
func fillVersionPublishing(version *driver.AzureGalleryImageVersion, location string) error {
	if version.ReplicaCount == 0 {
		version.ReplicaCount = defaultReplicaCount
	}

	if err := oneOf("storageAccountType", &version.StorageAccountType, defaultStorageAccount,
		"Standard_LRS", "Standard_ZRS", "Premium_LRS", "PremiumV2_LRS"); err != nil {
		return err
	}

	if err := oneOf("replicationMode", &version.ReplicationMode, replicationModeFull,
		replicationModeFull, replicationModeShallow); err != nil {
		return err
	}

	if len(version.TargetRegions) == 0 {
		version.TargetRegions = []driver.AzureGalleryTargetRegion{{Name: location}}
	}

	for i := range version.TargetRegions {
		tr := &version.TargetRegions[i]
		if tr.RegionalReplicaCount == 0 {
			tr.RegionalReplicaCount = version.ReplicaCount
		}

		if tr.StorageAccountType == "" {
			tr.StorageAccountType = version.StorageAccountType
		}
	}

	return nil
}

// GetGalleryImageVersion returns one image version.
func (m *Mock) GetGalleryImageVersion(
	_ context.Context, subscription, resourceGroup, gallery, image, name string,
) (*driver.AzureGalleryImageVersion, error) {
	v, ok := m.galleryImageVersions.Get(childKey(subscription, resourceGroup, gallery+"/"+image, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound,
			"The Resource 'Microsoft.Compute/galleries/%s/images/%s/versions/%s' under resource group '%s' was not found.",
			gallery, image, name, resourceGroup)
	}

	out := cloneGalleryImageVersion(v)

	return &out, nil
}

// ListGalleryImageVersions lists the versions of an image definition, which
// must exist.
func (m *Mock) ListGalleryImageVersions(
	ctx context.Context, subscription, resourceGroup, gallery, image string,
) ([]driver.AzureGalleryImageVersion, error) {
	if _, err := m.GetGalleryImage(ctx, subscription, resourceGroup, gallery, image); err != nil {
		return nil, err
	}

	return m.galleryImageVersionsOf(subscription, resourceGroup, gallery, image), nil
}

// DeleteGalleryImageVersion removes an image version.
//
//cloudemu:operation arm
func (m *Mock) DeleteGalleryImageVersion(ctx context.Context, subscription, resourceGroup, gallery, image, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Compute/galleries/images/versions",
		gallery, image, name)

	m.treeMu.Lock()
	defer m.treeMu.Unlock()

	if !m.galleryImageVersions.Delete(childKey(subscription, resourceGroup, gallery+"/"+image, name)) {
		return cerrors.Newf(cerrors.NotFound, "gallery image version %q not found", name)
	}

	return nil
}

// AllGalleries lists every gallery across subscriptions, for the
// cross-service inventory.
func (m *Mock) AllGalleries(_ context.Context) ([]driver.AzureGallery, error) {
	return sortedClones(m.galleries.All(), cloneGallery, nil), nil
}

// AllGalleryImages lists every image definition across subscriptions, for
// the cross-service inventory.
func (m *Mock) AllGalleryImages(_ context.Context) ([]driver.AzureGalleryImage, error) {
	return sortedClones(m.galleryImages.All(), cloneGalleryImage, nil), nil
}

// AllGalleryImageVersions lists every image version across subscriptions, for
// the cross-service inventory.
func (m *Mock) AllGalleryImageVersions(_ context.Context) ([]driver.AzureGalleryImageVersion, error) {
	return sortedClones(m.galleryImageVersions.All(), cloneGalleryImageVersion, nil), nil
}
