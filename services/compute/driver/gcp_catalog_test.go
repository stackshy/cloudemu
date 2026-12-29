package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestGCPCatalogLookups(t *testing.T) {
	machine, err := FindGCPMachineType("e2-medium")
	assert.NoError(t, err)
	assert.EqualValues(t, 4096, machine.MemoryMb)

	img, err := FindGCPPublicImageFamily("debian-cloud", "debian-12")
	assert.NoError(t, err)

	named, err := FindGCPPublicImage("debian-cloud", img.Name)
	assert.NoError(t, err)
	assert.Equal(t, img, named)

	assert.NoError(t, CheckGCPScope("p", "zones", "us-central1-a"))
	assert.NoError(t, CheckGCPScope("p", "regions", "us-central1"))

	_, noMachine := FindGCPMachineType("none")
	_, noImage := FindGCPPublicImage("debian-cloud", "none")
	_, noFamily := FindGCPPublicImageFamily("debian-cloud", "none")

	for want, err := range map[string]error{
		"unknown machine type: none": noMachine,
		"The resource 'projects/debian-cloud/global/images/none' was not found":        noImage,
		"The resource 'projects/debian-cloud/global/images/family/none' was not found": noFamily,
		"The resource 'projects/p/zones/us-central1' was not found":                    CheckGCPScope("p", "zones", "us-central1"),
		"The resource 'projects/p/regions/moon1' was not found":                        CheckGCPScope("p", "regions", "moon1"),
		"The resource 'projects/p/global/x' was not found":                             CheckGCPScope("p", "global", "x"),
	} {
		assert.True(t, cerrors.IsNotFound(err), want)
		assert.Equal(t, want, cerrors.Message(err))
	}
}
