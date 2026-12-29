package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestGCPPeeringDirection(t *testing.T) {
	for in, want := range map[string]string{"": GCPPeeringIncoming, "INCOMING": GCPPeeringIncoming, "OUTGOING": GCPPeeringOutgoing} {
		got, err := GCPPeeringDirection(in)
		assert.NoError(t, err)
		assert.Equal(t, want, got)
	}

	_, err := GCPPeeringDirection("BAD")
	assert.True(t, cerrors.IsInvalidArgument(err))
}

func TestCheckGCPSystemRouteDelete(t *testing.T) {
	assert.NoError(t, CheckGCPSystemRouteDelete("r", true))
	assert.True(t, cerrors.IsInvalidArgument(CheckGCPSystemRouteDelete("r", false)))
}

func TestCheckGCPAddressFree(t *testing.T) {
	assert.NoError(t, CheckGCPAddressFree("a", nil))
	assert.Equal(t, GCPReasonResourceInUse, cerrors.ReasonOf(CheckGCPAddressFree("a", []string{"vm"})))
}
