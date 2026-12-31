package topology

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// describeOnly hides every optional capability of a compute service.
type describeOnly struct{ computedriver.Compute }

func TestClaimInstance(t *testing.T) {
	engine, computeMock, _ := newOCIEngine(t)
	ctx := t.Context()

	launched, err := computeMock.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: ociPlatformImage(t, computeMock), InstanceType: "VM.Standard.E4.Flex",
	}, 1)
	require.NoError(t, err)

	for name, e := range map[string]*Engine{
		"resolver":    engine,
		"no resolver": New(describeOnly{computeMock}, nil, nil),
	} {
		t.Run(name, func(t *testing.T) {
			id, err := e.ClaimInstance(ctx, launched[0].ID)
			require.NoError(t, err)
			assert.Equal(t, launched[0].ID, id)

			_, err = e.ClaimInstance(ctx, "missing")
			assert.True(t, cerrors.IsNotFound(err), "err = %v", err)
		})
	}
}

func TestResolveWithoutDNS(t *testing.T) {
	_, err := New(nil, nil, nil).Resolve(t.Context(), "app.example.com")
	assert.True(t, cerrors.GetCode(err) == cerrors.Unimplemented, "err = %v", err)
}
