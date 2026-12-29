package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckRegion(t *testing.T) {
	assert.NoError(t, CheckRegion("job", "a", "us-east1", ""))
	assert.NoError(t, CheckRegion("job", "a", "", "us-east1"))
	assert.NoError(t, CheckRegion("job", "a", "us-east1", "us-east1"))

	err := CheckRegion("job", "a", "us-west1", "us-east1")
	assert.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, `job "a" not found`, cerrors.Message(err))
}
