package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// GCPPublicImage is one entry of the read-only public image catalog: the images
// Google publishes in projects such as debian-cloud. Deprecated marks an older
// image a family has moved past, so getFromFamily skips it.
type GCPPublicImage struct {
	Project     string
	Name        string
	Family      string
	Description string
	DiskSizeGb  int
	CreatedAt   string
	Deprecated  bool
	Replacement string
}

// Public image projects and the build date of their current images.
const (
	debianProject = "debian-cloud"
	debian12      = "debian-12"
	builtAt       = "2025-04-15T00:00:00.000-07:00"

	// Boot disk sizes GCP reports for these images.
	linuxDiskGb   = 10
	rhelDiskGb    = 20
	windowsDiskGb = 50
)

// publicImageCatalog lists, per public project, the newest image of each common
// family plus one deprecated predecessor, with real-style names. Real GCP
// publishes many more; this covers the families Terraform and gcloud examples
// reference.
func publicImageCatalog() []GCPPublicImage {
	img := func(project, name, family, desc string, sizeGb int) GCPPublicImage {
		return GCPPublicImage{Project: project, Name: name, Family: family, Description: desc, DiskSizeGb: sizeGb, CreatedAt: builtAt}
	}

	oldDebian := img(debianProject, "debian-12-bookworm-v20240910", debian12,
		"Debian, Debian GNU/Linux, 12 (bookworm), amd64 built on 20240910", linuxDiskGb)
	oldDebian.CreatedAt = "2024-09-10T00:00:00.000-07:00"
	oldDebian.Deprecated = true
	oldDebian.Replacement = "debian-12-bookworm-v20250415"

	return []GCPPublicImage{
		oldDebian,
		img(debianProject, "debian-12-bookworm-v20250415", debian12,
			"Debian, Debian GNU/Linux, 12 (bookworm), amd64 built on 20250415", linuxDiskGb),
		img(debianProject, "debian-11-bullseye-v20250415", "debian-11",
			"Debian, Debian GNU/Linux, 11 (bullseye), amd64 built on 20250415", linuxDiskGb),
		img("ubuntu-os-cloud", "ubuntu-2204-jammy-v20250415", "ubuntu-2204-lts",
			"Canonical, Ubuntu, 22.04 LTS, amd64 jammy image built on 2025-04-15", linuxDiskGb),
		img("ubuntu-os-cloud", "ubuntu-2404-noble-amd64-v20250415", "ubuntu-2404-lts-amd64",
			"Canonical, Ubuntu, 24.04 LTS, amd64 noble image built on 2025-04-15", linuxDiskGb),
		img("cos-cloud", "cos-stable-117-18613-164-38", "cos-stable",
			"Google, cos-stable-117-18613-164-38, Container-Optimized OS", linuxDiskGb),
		img("rocky-linux-cloud", "rocky-linux-9-v20250415", "rocky-linux-9",
			"Rocky Linux, Rocky Linux, 9, x86_64 built on 20250415", rhelDiskGb),
		img("centos-cloud", "centos-stream-9-v20250415", "centos-stream-9",
			"CentOS, CentOS, Stream 9, x86_64 built on 20250415", rhelDiskGb),
		img("windows-cloud", "windows-server-2022-dc-v20250415", "windows-2022",
			"Microsoft, Windows Server, 2022 Datacenter, x64 built on 20250415", windowsDiskGb),
	}
}

// IsGCPPublicImageProject reports whether project is one of the public image
// projects the catalog serves. Those projects are read-only.
func IsGCPPublicImageProject(project string) bool {
	return len(GCPPublicImages(project)) > 0
}

// GCPPublicImages returns every catalog image in project.
func GCPPublicImages(project string) []GCPPublicImage {
	var out []GCPPublicImage

	for _, img := range publicImageCatalog() {
		if img.Project == project {
			out = append(out, img)
		}
	}

	return out
}

// GetGCPPublicImage returns the catalog image named name in project.
func GetGCPPublicImage(project, name string) (GCPPublicImage, bool) {
	for _, img := range GCPPublicImages(project) {
		if img.Name == name {
			return img, true
		}
	}

	return GCPPublicImage{}, false
}

// GCPPublicImageFromFamily returns the newest non-deprecated catalog image of
// family in project, as images.getFromFamily does.
func GCPPublicImageFromFamily(project, family string) (GCPPublicImage, bool) {
	var (
		best  GCPPublicImage
		found bool
	)

	for _, img := range GCPPublicImages(project) {
		if img.Family != family || img.Deprecated {
			continue
		}

		if !found || img.CreatedAt > best.CreatedAt {
			best, found = img, true
		}
	}

	return best, found
}

// FindGCPPublicImage is GetGCPPublicImage with the error images.get answers.
func FindGCPPublicImage(project, name string) (GCPPublicImage, error) {
	img, ok := GetGCPPublicImage(project, name)
	if !ok {
		return img, gcpImageNotFound(project, name)
	}

	return img, nil
}

// FindGCPPublicImageFamily is GCPPublicImageFromFamily with the error
// images.getFromFamily answers.
func FindGCPPublicImageFamily(project, family string) (GCPPublicImage, error) {
	img, ok := GCPPublicImageFromFamily(project, family)
	if !ok {
		return img, gcpImageNotFound(project, "family/"+family)
	}

	return img, nil
}

func gcpImageNotFound(project, name string) error {
	return cerrors.New(cerrors.NotFound, "The resource 'projects/"+project+"/global/images/"+name+"' was not found")
}
