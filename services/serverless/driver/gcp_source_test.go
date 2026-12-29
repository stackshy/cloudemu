package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckGCPSource(t *testing.T) {
	code := []byte("zip")
	assert.NoError(t, CheckGCPUploadedSource(code))
	assert.NoError(t, CheckGCPSourceArchive("gs://b/o", code))

	assert.Equal(t, "unknown or already-consumed sourceUploadUrl", cerrors.Message(CheckGCPUploadedSource(nil)))
	assert.Equal(t, `sourceArchiveUrl "gs://b/o" resolves to an empty object`, cerrors.Message(CheckGCPSourceArchive("gs://b/o", nil)))
}
