package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckGCPUpdateIdentity(t *testing.T) {
	assert.NoError(t, CheckGCPUpdateIdentity("vm", "vm", "a-b=", "a+b="))
	assert.NoError(t, CheckGCPUpdateIdentity("vm", "", "x", "x"))
	assert.EqualError(t, CheckGCPUpdateIdentity("vm", "other", "", "x"),
		"InvalidArgument: Invalid value for field 'resource.name': 'other'. Use setName to rename an instance.")
	assert.EqualError(t, CheckGCPUpdateIdentity("vm", "vm", "", "x"),
		"InvalidArgument: Required field 'resource.fingerprint' not specified")
	assert.Equal(t, "conditionNotMet", cerrors.ReasonOf(CheckGCPUpdateIdentity("vm", "vm", "old", "x")))
}

func TestCheckGCPFingerprintOfNoInterface(t *testing.T) {
	err := CheckGCPFingerprint("fingerprint", "network interface fingerprint", "x", "")
	assert.Equal(t, "network interface fingerprint does not match; the resource was modified concurrently", cerrors.Message(err))
}

func TestCheckGCPInterface(t *testing.T) {
	assert.NoError(t, CheckGCPInterface(GCPInterfaceName))
	assert.True(t, cerrors.IsInvalidArgument(CheckGCPInterface("")))
}

func TestGCPFixedChange(t *testing.T) {
	assert.NoError(t, GCPFixedChange{}.Check())
	assert.ErrorContains(t, GCPFixedChange{Hostname: "a.b", Disks: true, NetworkInterfaces: true}.Check(), "resource.hostname")
	assert.ErrorContains(t, GCPFixedChange{Disks: true, NetworkInterfaces: true}.Check(), "resource.disks")
	assert.ErrorContains(t, GCPFixedChange{NetworkInterfaces: true}.Check(), "resource.networkInterfaces")
}

func TestCheckGCPRestartAllowed(t *testing.T) {
	assert.NoError(t, CheckGCPRestartAllowed(true, true, "restart"))
	assert.NoError(t, CheckGCPRestartAllowed(true, false, ""))
	assert.NoError(t, CheckGCPRestartAllowed(false, true, ""))
	assert.True(t, cerrors.IsInvalidArgument(CheckGCPRestartAllowed(true, true, "REFRESH")))
}

func TestCheckGCPDiskFree(t *testing.T) {
	assert.NoError(t, CheckGCPDiskFree("d", nil))

	err := CheckGCPDiskFree("d", []string{"a", "b"})
	assert.Equal(t, "resourceInUseByAnotherResource", cerrors.ReasonOf(err))
	assert.Equal(t, "The disk resource 'd' is already being used by 'a'", cerrors.Message(err))
}
