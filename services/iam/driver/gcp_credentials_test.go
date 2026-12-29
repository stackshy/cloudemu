package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckGCPAccountProject(t *testing.T) {
	assert.NoError(t, CheckGCPAccountProject("", "p"))
	assert.NoError(t, CheckGCPAccountProject("p", "p"))
	assert.True(t, cerrors.IsNotFound(CheckGCPAccountProject("p", "other")))
}
