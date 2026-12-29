package compute

import (
	"encoding/json"
	"reflect"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func requiredField(field string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Required field '%s' not specified", field)
}

func invalidField(field, value, why string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field '%s': '%s'. %s", field, value, why)
}

// checkFixedOnUpdate rejects a PUT that would change what instances.update does
// not change here: the hostname, the attached disks and the network interface.
// Each has its own method.
func checkFixedOnUpdate(current *instanceResponse, req *instanceRequest) error {
	if req.Hostname != "" && req.Hostname != current.Hostname {
		return invalidField("resource.hostname", req.Hostname, "The hostname cannot be changed.")
	}

	if !sameDisks(current.Disks, req.Disks) {
		return invalidField("resource.disks", "", "Disks cannot be changed with update; use attachDisk, detachDisk or setDiskAutoDelete.")
	}

	if !sameNICs(current.NetworkInterfaces, req.NetworkInterfaces) {
		return invalidField("resource.networkInterfaces", "",
			"Network interfaces cannot be changed with update; use updateNetworkInterface or add and delete access configs.")
	}

	return nil
}

// kept reports whether a requested value leaves current as it is. An omitted
// value does.
func kept(requested, current string) bool {
	return requested == "" || lastSegment(requested) == lastSegment(current)
}

func sameDisks(current, requested []attachedDisk) bool {
	if len(current) != len(requested) {
		return false
	}

	for i := range requested {
		c, r := &current[i], &requested[i]
		if r.Boot != c.Boot || r.AutoDelete != c.AutoDelete || !kept(r.DeviceName, c.DeviceName) ||
			!kept(r.Source, c.Source) || !kept(r.Mode, c.Mode) {
			return false
		}
	}

	return true
}

func sameNICs(current, requested []networkInterface) bool {
	if len(current) != len(requested) {
		return false
	}

	for i := range requested {
		c, r := &current[i], &requested[i]
		if !kept(r.Network, c.Network) || !kept(r.Subnetwork, c.Subnetwork) || !kept(r.StackType, c.StackType) ||
			(r.NetworkIP != "" && r.NetworkIP != c.NetworkIP) || !sameAliases(c.AliasIPRanges, r.AliasIPRanges) ||
			!sameAccessConfigs(c.AccessConfigs, r.AccessConfigs) {
			return false
		}
	}

	return true
}

func sameAliases(current, requested json.RawMessage) bool {
	decode := func(raw json.RawMessage) []any {
		var v []any
		if json.Unmarshal(raw, &v) != nil || len(v) == 0 {
			return nil
		}

		return v
	}

	return reflect.DeepEqual(decode(current), decode(requested))
}

func sameAccessConfigs(current, requested []accessConfig) bool {
	if len(current) != len(requested) {
		return false
	}

	for i := range requested {
		c, r := &current[i], &requested[i]
		if !kept(r.Name, c.Name) || !kept(r.NatIP, c.NatIP) || !kept(r.NetworkTier, c.NetworkTier) ||
			r.SetPublicPtr != c.SetPublicPtr || r.PublicPtrDomainName != c.PublicPtrDomainName {
			return false
		}
	}

	return true
}
