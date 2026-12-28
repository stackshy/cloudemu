package vpc

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	addressTypeExternal = "EXTERNAL"
	defaultNetworkTier  = "PREMIUM"

	maxPrefix        = 128
	minPeeringPrefix = 8
	maxPeeringPrefix = 29

	// publicIPAttempts bounds the search for a public IP that no other address
	// of the project has.
	publicIPAttempts = 16
	// firstPublicOctet starts 34.0.0.0/8 and 35.0.0.0/8, where external
	// addresses come from.
	firstPublicOctet = 34

	fieldAddressType = "addressType"
	fieldNetworkTier = "networkTier"
	fieldPurpose     = "purpose"
)

// addressValues are the values of the enum fields of an address, in the order
// they are checked.
func addressValues() []struct {
	field   string
	allowed []string
} {
	return []struct {
		field   string
		allowed []string
	}{
		{fieldAddressType, []string{addressTypeInternal, addressTypeExternal}},
		{fieldNetworkTier, []string{defaultNetworkTier, "STANDARD"}},
		{"ipVersion", []string{"IPV4", "IPV6"}},
		{fieldPurpose, []string{
			"GCE_ENDPOINT", "DNS_RESOLVER", purposeVPCPeering, "NAT_AUTO", "IPSEC_INTERCONNECT", purposeSharedVIP,
			"PRIVATE_SERVICE_CONNECT", "PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP0",
			"PASSTHROUGH_LOAD_BALANCER_AVAILABILITY_GROUP1",
		}},
	}
}

// NewAddressGCP implements driver.GCPNetworkChecks.
func (m *Mock) NewAddressGCP(ctx context.Context, addr *driver.GCPAddress) (json.RawMessage, error) {
	if m.addresses.Has(addressKey(addr.Project, addr.Scope, addr.Name)) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "address %s already exists", addr.Name)
	}

	var obj map[string]any
	if err := json.Unmarshal(addr.Body, &obj); err != nil || obj == nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "address body must be a JSON object")
	}

	if err := checkNewName(addr.Name); err != nil {
		return nil, err
	}

	if err := checkAddressFields(obj); err != nil {
		return nil, err
	}

	if err := m.fillAddress(ctx, addr, obj); err != nil {
		return nil, err
	}

	return json.Marshal(obj)
}

func checkAddressFields(obj map[string]any) error {
	for _, e := range addressValues() {
		if v := str(obj, e.field); v != "" && !slices.Contains(e.allowed, v) {
			return invalidField("resource."+e.field, v, "Not a valid value for this field.")
		}
	}

	prefix, _ := num(obj, fieldPrefixLength)
	if prefix < 0 || prefix > maxPrefix {
		return invalidField("resource.prefixLength", strconv.Itoa(int(prefix)), "Must be between 0 and 128.")
	}

	if str(obj, fieldPurpose) != purposeVPCPeering {
		return nil
	}

	if str(obj, fieldNetwork) == "" {
		return missingField("resource.network")
	}

	if prefix < minPeeringPrefix || prefix > maxPeeringPrefix {
		return invalidField("resource.prefixLength", "", "A VPC_PEERING range needs a prefixLength between 8 and 29.")
	}

	return nil
}

// fillAddress sets the type, the tier and the IP that the caller left out. An
// INTERNAL address in a subnetwork and a VPC_PEERING range get theirs when they
// are stored.
func (m *Mock) fillAddress(ctx context.Context, addr *driver.GCPAddress, obj map[string]any) error {
	if str(obj, fieldAddressType) == "" {
		obj[fieldAddressType] = addressTypeExternal
	}

	if needsPeeringRange(obj) {
		return nil
	}

	external := str(obj, fieldAddressType) == addressTypeExternal
	if external && str(obj, fieldNetworkTier) == "" {
		obj[fieldNetworkTier] = defaultNetworkTier
	}

	switch {
	case str(obj, fieldAddress) != "":
		return nil
	case external:
		obj[fieldAddress] = m.publicIP(addr)
		return nil
	case internalAddressSubnet(addr, obj) != "":
		return nil
	}

	ip, err := m.AllocateGCPAddressIP(ctx)
	obj[fieldAddress] = ip

	return err
}

// ExternalIPGCP implements driver.GCPNetworkChecks.
func (m *Mock) ExternalIPGCP(ctx context.Context, scope, name string) string {
	return m.publicIP(&driver.GCPAddress{Project: m.project(ctx), Scope: scope, Name: name})
}

// publicIP derives a stable IP from the identity of an external address.
func (m *Mock) publicIP(addr *driver.GCPAddress) string {
	taken := map[string]bool{}

	for _, a := range m.addresses.All() {
		if obj, err := addressObject(a.Body); err == nil && a.Project == addr.Project {
			taken[str(obj, fieldAddress)] = true
		}
	}

	ip := ""

	for attempt := range publicIPAttempts {
		h := fnv.New32a()
		_, _ = h.Write([]byte(addr.Project + "/" + addr.Scope + "/" + addr.Name + "#" + strconv.Itoa(attempt)))

		const octets = 254

		v := h.Sum32()
		ip = strconv.Itoa(firstPublicOctet+int(v&1)) + "." + strconv.Itoa(int(v%octets)+1) + "." +
			strconv.Itoa(int((v>>8)%octets)+1) + "." + strconv.Itoa(int((v>>16)%octets)+1)

		if !taken[ip] {
			break
		}
	}

	return ip
}
