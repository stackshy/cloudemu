package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckClusterIDFree(t *testing.T) {
	assert.NoError(t, CheckClusterIDFree("a", false))

	err := CheckClusterIDFree("a", true)
	assert.True(t, cerrors.IsAlreadyExists(err))
	assert.Equal(t, "cluster a already exists", cerrors.Message(err))
}

func TestVersionOrDefault(t *testing.T) {
	assert.Equal(t, StubMasterVer, VersionOrDefault(""))
	assert.Equal(t, "1.31", VersionOrDefault("1.31"))
}
