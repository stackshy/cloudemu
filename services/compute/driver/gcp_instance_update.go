package driver

import (
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// GCPInterfaceName is the one network interface an instance has here.
const GCPInterfaceName = "nic0"

// gcpActionRestart is the mostDisruptiveAllowedAction that lets
// instances.update restart a running instance.
const gcpActionRestart = "RESTART"

func gcpRequiredField(field string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Required field '%s' not specified", field)
}

func gcpInvalidField(field, value, why string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field '%s': '%s'. %s", field, value, why)
}

// CheckGCPInterface refuses an interface an instance does not have.
func CheckGCPInterface(nic string) error {
	if nic == GCPInterfaceName {
		return nil
	}

	return gcpInvalidField("networkInterface", nic, "No such network interface.")
}

// CheckGCPFingerprint requires a change to carry the fingerprint in field and
// refuses one that is not current. what names the fingerprint in the error. An
// empty current matches nothing.
func CheckGCPFingerprint(field, what, sent, current string) error {
	switch {
	case sent == "":
		return gcpRequiredField(field)
	case current == "" || !SameGCPFingerprint(sent, current):
		return cerrors.NewReason(cerrors.Aborted, netdriver.GCPReasonConditionNotMet,
			what+" does not match; the resource was modified concurrently")
	default:
		return nil
	}
}

// CheckGCPUpdateIdentity checks that an instances.update body names the instance
// it is sent to and was read from its current state.
func CheckGCPUpdateIdentity(name, sentName, sentFingerprint, current string) error {
	if sentName != "" && sentName != name {
		return gcpInvalidField("resource.name", sentName, "Use setName to rename an instance.")
	}

	return CheckGCPFingerprint("resource.fingerprint", "fingerprint", sentFingerprint, current)
}

// GCPFixedChange is what an instances.update body changes of the parts of an
// instance that have methods of their own. Hostname is empty when it stays.
type GCPFixedChange struct {
	Hostname          string
	Disks             bool
	NetworkInterfaces bool
}

// Check refuses any such change.
func (c GCPFixedChange) Check() error {
	switch {
	case c.Hostname != "":
		return gcpInvalidField("resource.hostname", c.Hostname, "The hostname cannot be changed.")
	case c.Disks:
		return gcpInvalidField("resource.disks", "",
			"Disks cannot be changed with update; use attachDisk, detachDisk or setDiskAutoDelete.")
	case c.NetworkInterfaces:
		return gcpInvalidField("resource.networkInterfaces", "",
			"Network interfaces cannot be changed with update; use updateNetworkInterface or add and delete access configs.")
	default:
		return nil
	}
}

// CheckGCPRestartAllowed refuses a change that restarts a running instance unless
// the caller's mostDisruptiveAllowedAction is RESTART.
func CheckGCPRestartAllowed(restart, running bool, allowed string) error {
	if !restart || !running || strings.EqualFold(allowed, gcpActionRestart) {
		return nil
	}

	return cerrors.New(cerrors.InvalidArgument,
		"This update requires a RESTART of the instance. Set mostDisruptiveAllowedAction to RESTART or stop the instance.")
}

// CheckGCPDiskFree refuses to delete a disk while an instance uses it. disk and
// users are links.
func CheckGCPDiskFree(disk string, users []string) error {
	if len(users) == 0 {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, netdriver.GCPReasonResourceInUse,
		"The disk resource '"+disk+"' is already being used by '"+users[0]+"'")
}
