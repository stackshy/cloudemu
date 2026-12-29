package vpc

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	fieldInterconnect = "interconnect"
	fieldAdminEnabled = "adminEnabled"
	fieldLinkCount    = "requestedLinkCount"
	fieldVlan         = "vlanTag8021q"
	fieldType         = "type"
	fieldLinkType     = "linkType"
	fieldBandwidth    = "bandwidth"
	fieldStackType    = "stackType"
	fieldOperational  = "operationalStatus"
	fieldMTU          = "mtu"

	stateActive       = "ACTIVE"
	operationalActive = "OS_ACTIVE"

	typeDedicated = "DEDICATED"
	typePartner   = "PARTNER"

	minVlan, maxVlan = 2, 4093
	maxLinkCount     = 8

	defaultAttachmentMTU = 1440
	// linkLocalSubnets is how many /29 blocks of 169.254.0.0/16 attachments
	// draw their BGP addresses from.
	linkLocalSubnets = 8192
)

func interconnectSpec(collection string) netSpec {
	if collection == ColInterconnects {
		return netSpec{
			kind: "compute#interconnect", global: true, labels: true, prepare: prepareInterconnect,
			patchable: []string{
				fieldDescription, fieldAdminEnabled, fieldLinkCount, "nocContactEmail", "macsec",
				"macsecEnabled", fieldLinkType, "aaiEnabled", "applicationAwareInterconnect",
			},
		}
	}

	return netSpec{
		kind: "compute#interconnectAttachment", regional: true, labels: true, prepare: prepareAttachment,
		patchable: []string{fieldDescription, fieldAdminEnabled, fieldBandwidth, fieldMTU, fieldRouter, fieldStackType},
	}
}

func prepareInterconnect(_ *Mock, key driver.GCPNetKey, obj map[string]any) error {
	for _, f := range []string{"interconnectType", fieldLinkType} {
		if str(obj, f) == "" {
			return requiredField("resource." + f)
		}
	}

	if err := checkInterconnect(obj); err != nil {
		return err
	}

	setDefault(obj, fieldAdminEnabled, true)

	obj[fieldState] = stateActive
	obj[fieldOperational] = operationalActive
	obj["googleReferenceId"] = "ic-" + strconv.FormatUint(uint64(hash32(netPath(key))), 10)

	return nil
}

// checkInterconnect validates the fields an insert or a patch may set, and
// provisions the requested link count.
func checkInterconnect(obj map[string]any) error {
	if err := checkEnum(obj, "interconnectType", "DEDICATED", "PARTNER", "IT_PRIVATE"); err != nil {
		return err
	}

	if err := checkEnum(obj, fieldLinkType, "LINK_TYPE_ETHERNET_10G_LR", "LINK_TYPE_ETHERNET_100G_LR",
		"LINK_TYPE_ETHERNET_400G_LR4"); err != nil {
		return err
	}

	if err := checkBool(obj, fieldAdminEnabled); err != nil {
		return err
	}

	links, ok := num(obj, fieldLinkCount)
	if !ok || links < 1 || links > maxLinkCount || links != math.Trunc(links) {
		return invalidField("resource.requestedLinkCount", fmt.Sprint(obj[fieldLinkCount]),
			"Must be a whole number between 1 and 8.")
	}

	obj["provisionedLinkCount"] = links

	return nil
}

func prepareAttachment(m *Mock, key driver.GCPNetKey, obj map[string]any) error {
	setDefault(obj, fieldType, typeDedicated)

	if err := checkAttachmentEnums(obj); err != nil {
		return err
	}

	if str(obj, fieldRouter) == "" {
		return requiredField("resource.router")
	}

	router, _, err := m.existing(str(obj, fieldRouter), driver.GCPNetKey{
		Collection: ColRouters, Project: key.Project, Scope: key.Scope,
	})
	if err != nil {
		return err
	}

	obj[fieldRouter] = router

	setDefault(obj, fieldAdminEnabled, true)
	setDefault(obj, fieldStackType, "IPV4_ONLY")
	setDefault(obj, "encryption", "NONE")
	setDefault(obj, fieldMTU, float64(defaultAttachmentMTU))

	obj["googleReferenceId"] = "attachment-" + strconv.FormatUint(uint64(hash32(netPath(key))), 10)

	switch str(obj, fieldType) {
	case typePartner:
		return preparePartner(key, obj)
	default:
		return m.prepareDedicated(key, obj)
	}
}

func checkAttachmentEnums(obj map[string]any) error {
	checks := []struct {
		field   string
		allowed []string
	}{
		{fieldType, []string{typeDedicated, typePartner, "PARTNER_PROVIDER", "L2_DEDICATED"}},
		{"encryption", []string{"NONE", "IPSEC"}},
		{fieldStackType, []string{"IPV4_ONLY", "IPV4_IPV6"}},
		{"edgeAvailabilityDomain", []string{
			"AVAILABILITY_DOMAIN_1", "AVAILABILITY_DOMAIN_2", "AVAILABILITY_DOMAIN_ANY",
		}},
		{fieldBandwidth, []string{
			"BPS_50M", "BPS_100M", "BPS_200M", "BPS_300M", "BPS_400M", "BPS_500M", "BPS_1G", "BPS_2G",
			"BPS_5G", "BPS_10G", "BPS_20G", "BPS_50G", "BPS_100G", "BPS_400G",
		}},
	}

	for _, c := range checks {
		if err := checkEnum(obj, c.field, c.allowed...); err != nil {
			return err
		}
	}

	if err := checkBool(obj, fieldAdminEnabled); err != nil {
		return err
	}

	return checkAttachmentMTU(obj)
}

// checkAttachmentMTU accepts the MTUs a VLAN attachment supports.
func checkAttachmentMTU(obj map[string]any) error {
	raw, set := obj[fieldMTU]
	if !set || raw == nil {
		return nil
	}

	// mtu is an int64 field, which JSON clients may send as a string.
	if t, ok := raw.(string); ok {
		if n, err := strconv.ParseFloat(t, 64); err == nil {
			raw = n
			obj[fieldMTU] = n
		}
	}

	if v, ok := raw.(float64); ok {
		for _, allowed := range []float64{1440, 1460, 1500, 8896} {
			if v == allowed {
				return nil
			}
		}
	}

	return invalidField("resource.mtu", fmt.Sprint(raw), "Must be 1440, 1460, 1500 or 8896.")
}

// preparePartner leaves a Partner attachment waiting for the partner, who is
// given the pairing key.
func preparePartner(key driver.GCPNetKey, obj map[string]any) error {
	domain := "1"
	if strings.HasSuffix(str(obj, "edgeAvailabilityDomain"), "_2") {
		domain = "2"
	}

	obj["pairingKey"] = idgen.SyntheticGUID(netPath(key)) + "/" + key.Scope + "/" + domain
	obj[fieldState] = "PENDING_PARTNER"
	obj[fieldOperational] = "OS_UNPROVISIONED"

	return nil
}

func (m *Mock) prepareDedicated(key driver.GCPNetKey, obj map[string]any) error {
	if str(obj, fieldInterconnect) == "" {
		return requiredField("resource.interconnect")
	}

	ic, _, err := m.existing(str(obj, fieldInterconnect), driver.GCPNetKey{
		Collection: ColInterconnects, Project: key.Project, Scope: driver.GCPScopeGlobal,
	})
	if err != nil {
		return err
	}

	obj[fieldInterconnect] = ic

	setDefault(obj, fieldBandwidth, "BPS_10G")

	vlan, err := m.vlanTag(ic, obj)
	if err != nil {
		return err
	}

	obj[fieldVlan] = vlan
	obj["privateInterconnectInfo"] = map[string]any{"tag8021q": vlan}

	obj["cloudRouterIpAddress"], obj["customerRouterIpAddress"] = bgpAddresses(netPath(key))
	obj[fieldState] = stateActive
	obj[fieldOperational] = operationalActive

	return nil
}

// vlanTag keeps the caller's VLAN tag when it is free on the interconnect and
// otherwise picks the lowest free one. The caller holds netMu.
func (m *Mock) vlanTag(interconnect string, obj map[string]any) (int, error) {
	used := m.usedVlanTags(interconnect)

	if v, ok := num(obj, fieldVlan); ok && v != 0 {
		if v < minVlan || v > maxVlan || used[int(v)] {
			return 0, invalidField("resource.vlanTag8021q", strconv.Itoa(int(v)),
				"Must be an unused tag between 2 and 4093.")
		}

		return int(v), nil
	}

	for v := minVlan; v <= maxVlan; v++ {
		if !used[v] {
			return v, nil
		}
	}

	return 0, cerrors.New(cerrors.ResourceExhausted, "the interconnect has no free VLAN tag")
}

func (m *Mock) usedVlanTags(interconnect string) map[int]bool {
	used := map[int]bool{}

	for _, c := range m.childrenOf(ColAttachments, fieldInterconnect, interconnect) {
		if o, err := decodeObject(c.Body); err == nil {
			if v, ok := num(o, fieldVlan); ok {
				used[int(v)] = true
			}
		}
	}

	return used
}

// bgpAddresses gives an attachment its link-local /29 peering pair.
func bgpAddresses(seed string) (cloudRouter, customer string) {
	const perOctet, size = 32, 8

	block := int(hash32(seed) % linkLocalSubnets)
	prefix := "169.254." + strconv.Itoa(block/perOctet) + "."
	base := block % perOctet * size

	return prefix + strconv.Itoa(base+1) + "/29", prefix + strconv.Itoa(base+size/4) + "/29"
}
