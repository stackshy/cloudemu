package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGCPSinkUpdateMask(t *testing.T) {
	assert.Equal(t, "destination,filter,includeChildren", GCPSinkUpdateMask(""))
	assert.Equal(t, "disabled", GCPSinkUpdateMask("disabled"))
}
