package vpc

import (
	"math"
	"net"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	fieldCollector = "collectorIlb"
	fieldMirrored  = "mirroredResources"
	fieldFilter    = "filter"
	fieldURL       = "url"
	fieldSubnets   = "subnetworks"

	defaultMirrorPriority = 1000
	maxMirrorPriority     = 65535
)

func mirroringSpec() netSpec {
	return netSpec{
		kind: "compute#packetMirroring", regional: true, prepare: preparePacketMirroring,
		patchable: []string{fieldDescription, fieldPriority, fieldCollector, fieldMirrored, fieldFilter, "enable"},
	}
}

func preparePacketMirroring(m *Mock, key driver.GCPNetKey, obj map[string]any) error {
	network := object(obj, fieldNetwork)

	path, err := m.networkRef(str(network, fieldURL), key.Project)
	if err != nil {
		return err
	}

	obj[fieldNetwork] = map[string]any{fieldURL: path, "canonicalUrl": path}

	setDefault(obj, fieldPriority, float64(defaultMirrorPriority))
	setDefault(obj, "enable", "TRUE")

	return m.checkMirroring(key, obj)
}

// checkMirroring validates the fields a packet mirroring can also patch.
func (m *Mock) checkMirroring(key driver.GCPNetKey, obj map[string]any) error {
	if err := checkEnum(obj, "enable", "TRUE", "FALSE"); err != nil {
		return err
	}

	if err := checkNumber(obj, fieldPriority); err != nil {
		return err
	}

	if p, ok := num(obj, fieldPriority); ok && (p < 0 || p > maxMirrorPriority || p != math.Trunc(p)) {
		return invalidField("resource.priority", strconv.Itoa(int(p)), "Must be between 0 and 65535.")
	}

	collector := object(obj, fieldCollector)
	if str(collector, fieldURL) == "" {
		return requiredField("resource.collectorIlb.url")
	}

	url := relativeRef(str(collector, fieldURL), key.Project, "regions/"+key.Scope, "forwardingRules")
	collector[fieldURL] = url
	collector["canonicalUrl"] = url

	if err := checkMirrorFilter(object(obj, fieldFilter)); err != nil {
		return err
	}

	return m.checkMirrored(key, obj)
}

func checkMirrorFilter(filter map[string]any) error {
	if err := checkEnum(filter, fieldDirection, "BOTH", directionIn, directionOut); err != nil {
		return err
	}

	for _, c := range list(filter, "cidrRanges") {
		s, _ := c.(string)
		if _, _, err := net.ParseCIDR(s); err != nil {
			return invalidField("resource.filter.cidrRanges", s, "Must be a CIDR range.")
		}
	}

	return nil
}

// checkMirrored requires something to mirror, and subnetworks of the mirrored
// network in the policy's region.
func (m *Mock) checkMirrored(key driver.GCPNetKey, obj map[string]any) error {
	res := object(obj, fieldMirrored)
	if len(list(res, fieldSubnets))+len(list(res, "instances"))+len(list(res, "tags")) == 0 {
		return cerrors.New(cerrors.InvalidArgument,
			"Required field 'resource.mirroredResources' must name instances, subnetworks or tags")
	}

	network := str(object(obj, fieldNetwork), fieldURL)

	for _, raw := range list(res, fieldSubnets) {
		s, _ := raw.(map[string]any)

		path, err := m.subnetRef(str(s, fieldURL), key.Project, key.Scope, network)
		if err != nil {
			return err
		}

		s[fieldURL] = path
		s["canonicalUrl"] = path
	}

	for _, raw := range list(res, "instances") {
		i, _ := raw.(map[string]any)
		url := relativeRef(str(i, fieldURL), key.Project, "zones/"+key.Scope, "instances")
		i[fieldURL] = url
		i["canonicalUrl"] = url
	}

	return nil
}

// checkPatched re-runs the checks a patch can invalidate.
func (m *Mock) checkPatched(key driver.GCPNetKey, obj, patch map[string]any) error {
	switch key.Collection {
	case ColPacketMirrorings:
		return m.checkMirroring(key, obj)
	case ColInterconnects:
		return checkInterconnect(obj)
	case ColAttachments:
		if _, ok := patch[fieldRouter]; ok {
			path, _, err := m.existing(str(obj, fieldRouter), driver.GCPNetKey{
				Collection: ColRouters, Project: key.Project, Scope: key.Scope,
			})
			if err != nil {
				return err
			}

			obj[fieldRouter] = path
		}

		return checkAttachmentEnums(obj)
	case ColDelegated:
		return checkSubPrefixes(obj)
	case ColAdvertised:
		return checkEnum(obj, fieldStatus, advertisedStatuses()...)
	}

	return nil
}
