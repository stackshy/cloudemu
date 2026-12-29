package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckClusterIDFree(t *testing.T) {
	assert.NoError(t, CheckClusterIDFree("a", "another", false))

	err := CheckClusterIDFree("a", "another", true)
	assert.True(t, cerrors.IsAlreadyExists(err))
	assert.Contains(t, cerrors.Message(err), "cluster a already exists: the id is used by another cluster")
}
