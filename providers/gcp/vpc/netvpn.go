package vpc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"hash/fnv"
	"net"
	"sort"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	fieldInterfaces    = "interfaces"
	fieldVPNInterfaces = "vpnInterfaces"
	fieldIPAddress     = "ipAddress"
	fieldSharedSecret  = "sharedSecret"
	fieldVPNGateway    = "vpnGateway"
	fieldRouter        = "router"
	fieldPeerGCP       = "peerGcpGateway"
	fieldPeerExternal  = "peerExternalGateway"

	haInterfaceCount = 2
	maskedSecret     = "*************"
	defaultIKE       = 2
)

func hash32(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))

	return h.Sum32()
}

func vpnSpec(collection string) netSpec {
	switch collection {
	case ColVPNGateways:
		return netSpec{kind: "compute#vpnGateway", regional: true, labels: true, prepare: prepareVPNGateway}
	case ColVPNTunnels:
		return netSpec{kind: "compute#vpnTunnel", regional: true, labels: true, prepare: prepareVPNTunnel}
	default:
		return netSpec{
			kind: "compute#externalVpnGateway", global: true, labels: true, prepare: prepareExternalGateway,
		}
	}
}

func prepareVPNGateway(m *Mock, key driver.GCPNetKey, obj map[string]any) error {
	path, err := m.networkRef(str(obj, fieldNetwork), key.Project)
	if err != nil {
		return err
	}

	obj[fieldNetwork] = path
	setDefault(obj, fieldStackType, "IPV4_ONLY")
	setDefault(obj, "gatewayIpVersion", "IPV4")

	if invalid := checkGatewayEnums(obj); invalid != nil {
		return invalid
	}

	ifaces, err := m.gatewayInterfaces(key, list(obj, fieldVPNInterfaces))
	if err != nil {
		return err
	}

	obj[fieldVPNInterfaces] = ifaces

	return nil
}

func checkGatewayEnums(obj map[string]any) error {
	if err := checkEnum(obj, fieldStackType, "IPV4_ONLY", "IPV4_IPV6", "IPV6_ONLY"); err != nil {
		return err
	}

	return checkEnum(obj, "gatewayIpVersion", "IPV4", "IPV6")
}

// gatewayInterfaces builds the two interfaces of a HA VPN gateway. Each gets
// a public IP unless it runs over a VLAN attachment.
func (m *Mock) gatewayInterfaces(key driver.GCPNetKey, requested []any) ([]any, error) {
	if len(requested) != 0 && len(requested) != haInterfaceCount {
		return nil, invalidField("resource.vpnInterfaces", strconv.Itoa(len(requested)),
			"A HA VPN gateway has two interfaces.")
	}

	out := make([]any, 0, haInterfaceCount)

	for i := 0; i < haInterfaceCount; i++ {
		iface := map[string]any{fieldID: i}

		var attachment string

		if i < len(requested) {
			r, _ := requested[i].(map[string]any)
			attachment = str(r, "interconnectAttachment")
		}

		if attachment == "" {
			iface[fieldIPAddress] = hashedIP(netPath(key) + "#" + strconv.Itoa(i))
		} else {
			path, _, err := m.existing(attachment, driver.GCPNetKey{
				Collection: ColAttachments, Project: key.Project, Scope: key.Scope,
			})
			if err != nil {
				return nil, err
			}

			iface["interconnectAttachment"] = path
		}

		out = append(out, iface)
	}

	return out, nil
}

// interfaceCount is how many interfaces a redundancy type takes.
func interfaceCount(redundancy string) int {
	const four = 4

	switch redundancy {
	case "SINGLE_IP_INTERNALLY_REDUNDANT":
		return 1
	case "TWO_IPS_REDUNDANCY":
		return haInterfaceCount
	case "FOUR_IPS_REDUNDANCY":
		return four
	}

	return 0
}

func prepareExternalGateway(_ *Mock, _ driver.GCPNetKey, obj map[string]any) error {
	if err := checkEnum(obj, "redundancyType",
		"SINGLE_IP_INTERNALLY_REDUNDANT", "TWO_IPS_REDUNDANCY", "FOUR_IPS_REDUNDANCY"); err != nil {
		return err
	}

	ifaces := list(obj, fieldInterfaces)

	if want := interfaceCount(str(obj, "redundancyType")); want != 0 && len(ifaces) != want {
		return invalidField("resource.interfaces", strconv.Itoa(len(ifaces)),
			"The number of interfaces must match the redundancy type.")
	}

	seen := make(map[int]bool, haInterfaceCount)

	for _, raw := range ifaces {
		iface, _ := raw.(map[string]any)
		id, _ := num(iface, fieldID)

		if id < 0 || int(id) >= len(ifaces) || seen[int(id)] {
			return invalidField("resource.interfaces.id", strconv.Itoa(int(id)), "Interface ids must be unique.")
		}

		seen[int(id)] = true

		addr := str(iface, fieldIPAddress) + str(iface, "ipv6Address")
		if net.ParseIP(addr) == nil {
			return invalidField("resource.interfaces.ipAddress", addr, "Must be a valid IP address.")
		}
	}

	return nil
}

func prepareVPNTunnel(m *Mock, key driver.GCPNetKey, obj map[string]any) error {
	secret := str(obj, fieldSharedSecret)
	if secret == "" {
		return requiredField("resource.sharedSecret")
	}

	if str(obj, fieldVPNGateway) == "" {
		// Classic VPN needs a target VPN gateway, which is not emulated.
		return requiredField("resource.vpnGateway")
	}

	gateway, err := m.tunnelGateway(key, obj)
	if err != nil {
		return err
	}

	if err := m.tunnelPeer(key, obj); err != nil {
		return err
	}

	if err := m.tunnelRouter(key, obj, gateway); err != nil {
		return err
	}

	sum := sha256.Sum256([]byte(secret))
	obj["sharedSecretHash"] = base64.StdEncoding.EncodeToString(sum[:])
	obj[fieldSharedSecret] = maskedSecret

	setDefault(obj, "ikeVersion", defaultIKE)
	setDefault(obj, "localTrafficSelector", []any{allTrafficCIDR})
	setDefault(obj, "remoteTrafficSelector", []any{allTrafficCIDR})

	obj[fieldStatus] = "ESTABLISHED"
	obj["detailedStatus"] = "Tunnel is up and running."

	return nil
}

// tunnelGateway resolves the HA VPN gateway and interface of a tunnel.
func (m *Mock) tunnelGateway(key driver.GCPNetKey, obj map[string]any) (map[string]any, error) {
	path, gateway, err := m.existing(str(obj, fieldVPNGateway), driver.GCPNetKey{
		Collection: ColVPNGateways, Project: key.Project, Scope: key.Scope,
	})
	if err != nil {
		return nil, err
	}

	iface, _ := num(obj, "vpnGatewayInterface")
	if iface != 0 && iface != 1 {
		return nil, invalidField("resource.vpnGatewayInterface", strconv.Itoa(int(iface)), "Must be 0 or 1.")
	}

	obj[fieldVPNGateway] = path
	obj["vpnGatewayInterface"] = iface

	return gateway, nil
}

// tunnelPeer requires exactly one peer gateway, a GCP or an external one.
func (m *Mock) tunnelPeer(key driver.GCPNetKey, obj map[string]any) error {
	gcp, external := str(obj, fieldPeerGCP), str(obj, fieldPeerExternal)
	if (gcp == "") == (external == "") {
		return cerrors.New(cerrors.InvalidArgument,
			"Exactly one of peerGcpGateway and peerExternalGateway must be specified")
	}

	if gcp != "" {
		path, _, err := m.existing(gcp, driver.GCPNetKey{
			Collection: ColVPNGateways, Project: key.Project, Scope: key.Scope,
		})
		obj[fieldPeerGCP] = path

		return err
	}

	path, peer, err := m.existing(external, driver.GCPNetKey{
		Collection: ColExternalGateways, Project: key.Project, Scope: driver.GCPScopeGlobal,
	})
	if err != nil {
		return err
	}

	obj[fieldPeerExternal] = path

	id, ok := num(obj, "peerExternalGatewayInterface")
	if !ok || id < 0 || int(id) >= len(list(peer, fieldInterfaces)) {
		return invalidField("resource.peerExternalGatewayInterface", strconv.Itoa(int(id)),
			"Must name an interface of the external VPN gateway.")
	}

	return nil
}

// tunnelRouter requires a Cloud Router in the tunnel's region on the
// gateway's network: HA VPN only does dynamic routing.
func (m *Mock) tunnelRouter(key driver.GCPNetKey, obj, gateway map[string]any) error {
	if str(obj, fieldRouter) == "" {
		return requiredField("resource.router")
	}

	path, router, err := m.existing(str(obj, fieldRouter), driver.GCPNetKey{
		Collection: ColRouters, Project: key.Project, Scope: key.Scope,
	})
	if err != nil {
		return err
	}

	network := relativeRef(str(router, fieldNetwork), key.Project, driver.GCPScopeGlobal, "networks")
	if network != str(gateway, fieldNetwork) {
		return invalidField("resource.router", path, "The router must be on the VPN gateway's network.")
	}

	obj[fieldRouter] = path

	return nil
}

// GCPVPNGatewayStatus groups a gateway's tunnels by peer gateway.
func (m *Mock) GCPVPNGatewayStatus(_ context.Context, key driver.GCPNetKey) (json.RawMessage, error) {
	if _, ok := m.netResources.Get(netStoreKey(key)); !ok || key.Collection != ColVPNGateways {
		return nil, netNotFound(key)
	}

	byPeer := map[string][]any{}

	for _, t := range m.childrenOf(ColVPNTunnels, fieldVPNGateway, netPath(key)) {
		obj, err := decodeObject(t.Body)
		if err != nil {
			return nil, err
		}

		peerKey := fieldPeerGCP
		if str(obj, fieldPeerGCP) == "" {
			peerKey = fieldPeerExternal
		}

		peer := peerKey + " " + str(obj, peerKey)
		byPeer[peer] = append(byPeer[peer], map[string]any{
			"tunnelUrl": netPath(t.GCPNetKey), "localGatewayInterface": obj["vpnGatewayInterface"],
		})
	}

	peers := make([]string, 0, len(byPeer))
	for p := range byPeer {
		peers = append(peers, p)
	}

	sort.Strings(peers)

	conns := make([]any, 0, len(peers))
	for _, p := range peers {
		conns = append(conns, vpnConnection(p, byPeer[p]))
	}

	return json.Marshal(map[string]any{"result": map[string]any{"vpnConnections": conns}})
}

func vpnConnection(peer string, tunnels []any) map[string]any {
	kind, path := peer, ""

	for i := 0; i < len(peer); i++ {
		if peer[i] == ' ' {
			kind, path = peer[:i], peer[i+1:]
			break
		}
	}

	// Redundancy needs a tunnel on each of the gateway's two interfaces, not
	// just two tunnels.
	covered := map[any]bool{}

	for _, t := range tunnels {
		if m, ok := t.(map[string]any); ok {
			covered[m["localGatewayInterface"]] = true
		}
	}

	state := "CONNECTION_REDUNDANCY_MET"
	if len(covered) < haInterfaceCount {
		state = "CONNECTION_REDUNDANCY_NOT_MET"
	}

	return map[string]any{
		kind: path, "tunnels": tunnels,
		"highAvailabilityRequirementState": map[string]any{fieldState: state},
	}
}
