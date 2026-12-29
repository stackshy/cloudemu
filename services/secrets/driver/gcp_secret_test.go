package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckGCPReplication(t *testing.T) {
	assert.NoError(t, CheckGCPReplication(true))
	assert.Equal(t, "replication is required", cerrors.Message(CheckGCPReplication(false)))
}

func TestSecretVersionGCPState(t *testing.T) {
	assert.Equal(t, VersionEnabled, (&SecretVersion{}).GCPState())
	assert.Equal(t, VersionDisabled, (&SecretVersion{State: VersionDisabled}).GCPState())
}
