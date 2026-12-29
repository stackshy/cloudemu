package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestGCPRepositoryDefaults(t *testing.T) {
	assert.Equal(t, "DOCKER", GCPRepositoryFormat(nil))
	assert.Equal(t, "STANDARD_REPOSITORY", GCPRepositoryMode(nil))

	tags := map[string]string{GCPFormatTag: "NPM", GCPModeTag: "REMOTE_REPOSITORY"}
	assert.Equal(t, "NPM", GCPRepositoryFormat(tags))
	assert.Equal(t, "REMOTE_REPOSITORY", GCPRepositoryMode(tags))
}

func TestCheckGCPRepositoryFormat(t *testing.T) {
	assert.NoError(t, CheckGCPRepositoryFormat("NPM", []string{"DOCKER", "NPM"}))
	assert.Equal(t, "required", cerrors.ReasonOf(CheckGCPRepositoryFormat("", []string{"DOCKER"})))
}
