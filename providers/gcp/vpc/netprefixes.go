package vpc

import (
	"net"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	fieldCIDR         = "ipCidrRange"
	fieldParentPrefix = "parentPrefix"
	fieldSubPrefixes  = "publicDelegatedSubPrefixs"
	statusValidated   = "VALIDATED"
)

func advertisedStatuses() []string {
	return []string{
		"INITIAL", "PTR_CONFIGURED", statusValidated, "REVERSE_DNS_LOOKUP_FAILED", "PREFIX_CONFIGURATION_IN_PROGRESS",
		"PREFIX_CONFIGURATION_COMPLETE", "PREFIX_REMOVAL_IN_PROGRESS", "READY_TO_ANNOUNCE", "ANNOUNCED_TO_INTERNET",
	}
}

func prefixSpec(collection string) netSpec {
	if collection == ColAdvertised {
		return netSpec{
			kind: "compute#publicAdvertisedPrefix", global: true, fingerprint: true, prepare: prepareAdvertised,
			patchable: []string{fieldDescription, fieldStatus},
		}
	}

	return netSpec{
		kind: "compute#publicDelegatedPrefix", global: true, regional: true, fingerprint: true,
		prepare: prepareDelegated, patchable: []string{fieldDescription, fieldSubPrefixes},
	}
}

// parsePrefix returns the network of a required CIDR range.
func parsePrefix(obj map[string]any) (*net.IPNet, error) {
	s := str(obj, fieldCIDR)
	if s == "" {
		return nil, requiredField("resource.ipCidrRange")
	}

	ip, n, err := net.ParseCIDR(s)
	if err != nil || !ip.Equal(n.IP) {
		return nil, invalidField("resource.ipCidrRange", s, "Must be a valid CIDR range.")
	}

	return n, nil
}

func within(inner, outer *net.IPNet) bool {
	in, inBits := inner.Mask.Size()
	out, outBits := outer.Mask.Size()

	return inBits == outBits && in >= out && outer.Contains(inner.IP)
}

func prepareAdvertised(m *Mock, _ driver.GCPNetKey, obj map[string]any) error {
	want, err := parsePrefix(obj)
	if err != nil {
		return err
	}

	if err := checkEnum(obj, "pdpScope", "GLOBAL", "REGIONAL", "GLOBAL_AND_REGIONAL"); err != nil {
		return err
	}

	if other := m.overlappingPrefix(want, ColAdvertised, ""); other != "" {
		return invalidField("resource.ipCidrRange", str(obj, fieldCIDR), "It overlaps with "+other+".")
	}

	obj[fieldStatus] = statusValidated
	obj[fieldFingerprint] = contentFingerprint(obj)

	return nil
}

// overlappingPrefix returns the path of a prefix of collection, under parent
// when set, that overlaps want.
func (m *Mock) overlappingPrefix(want *net.IPNet, collection, parent string) string {
	for _, r := range m.netResources.All() {
		if r.Collection != collection {
			continue
		}

		obj, err := decodeObject(r.Body)
		if err != nil || (parent != "" && str(obj, fieldParentPrefix) != parent) {
			continue
		}

		if have, err := parsePrefix(obj); err == nil && (have.Contains(want.IP) || want.Contains(have.IP)) {
			return netPath(r.GCPNetKey)
		}
	}

	return ""
}

func prepareDelegated(m *Mock, key driver.GCPNetKey, obj map[string]any) error {
	want, err := parsePrefix(obj)
	if err != nil {
		return err
	}

	parent, parentObj, err := m.parentPrefix(key, str(obj, fieldParentPrefix))
	if err != nil {
		return err
	}

	have, err := parsePrefix(parentObj)
	if err != nil {
		return err
	}

	if !within(want, have) {
		return invalidField("resource.ipCidrRange", str(obj, fieldCIDR), "It must be inside the parent prefix.")
	}

	if other := m.overlappingPrefix(want, ColDelegated, parent); other != "" {
		return invalidField("resource.ipCidrRange", str(obj, fieldCIDR), "It overlaps with "+other+".")
	}

	obj[fieldParentPrefix] = parent
	obj[fieldStatus] = "ANNOUNCED"
	obj[fieldFingerprint] = contentFingerprint(obj)

	return checkSubPrefixes(obj)
}

// parentPrefix resolves a public advertised prefix or a public delegated one.
func (m *Mock) parentPrefix(key driver.GCPNetKey, ref string) (path string, obj map[string]any, err error) {
	if ref == "" {
		return "", nil, requiredField("resource.parentPrefix")
	}

	parent, ok := parseRef(relativeRef(ref, key.Project, driver.GCPScopeGlobal, ColAdvertised))
	if !ok {
		parent = driver.GCPNetKey{Collection: ColAdvertised, Project: key.Project, Scope: driver.GCPScopeGlobal}
	}

	return m.existing(ref, parent)
}

const maxSubPrefixes = 1000

func checkSubPrefixes(obj map[string]any) error {
	subs := list(obj, fieldSubPrefixes)
	if len(subs) > maxSubPrefixes {
		return invalidField("resource.publicDelegatedSubPrefixs", "", "Too many sub prefixes.")
	}

	outer, err := parsePrefix(obj)
	if err != nil {
		return err
	}

	for _, raw := range subs {
		s, _ := raw.(map[string]any)

		inner, err := parsePrefix(s)
		if err != nil {
			return err
		}

		if !within(inner, outer) {
			return invalidField("resource.publicDelegatedSubPrefixs.ipCidrRange", str(s, fieldCIDR),
				"It must be inside the delegated prefix.")
		}
	}

	return nil
}
