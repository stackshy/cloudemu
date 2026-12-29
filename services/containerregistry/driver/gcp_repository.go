package driver

import (
	"cmp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Repository tags that hold what Artifact Registry adds to a repository.
const (
	GCPFormatTag = "cloudemu:gcpArFormat"
	GCPModeTag   = "cloudemu:gcpArMode"
)

// CheckGCPRepositoryFormat requires a create to name one of formats, which the
// caller takes from the API's enum without FORMAT_UNSPECIFIED. There is no
// default: Artifact Registry refuses a repository without a format.
func CheckGCPRepositoryFormat(format string, formats []string) error {
	if slices.Contains(formats, format) {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, "required",
		"format is required and must be a valid enum (e.g. DOCKER, MAVEN, NPM, PYTHON, GO, GENERIC)")
}

// GCPRepositoryFormat returns the format of a repository. One made through the
// portable API holds images.
func GCPRepositoryFormat(tags map[string]string) string {
	return cmp.Or(tags[GCPFormatTag], "DOCKER")
}

// GCPRepositoryMode returns the mode of a repository.
func GCPRepositoryMode(tags map[string]string) string {
	return cmp.Or(tags[GCPModeTag], "STANDARD_REPOSITORY")
}
