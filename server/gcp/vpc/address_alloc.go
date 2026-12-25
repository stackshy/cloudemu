package vpc

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	addressTypeExternal = "EXTERNAL"
	addressTypeInternal = "INTERNAL"
	defaultNetworkTier  = "PREMIUM"

	// publicIPAttempts bounds the re-hashing done to dodge a public IP another
	// address of the project already holds.
	publicIPAttempts = 16
	// firstPublicOctet is the first octet of the 34.0.0.0/8 and 35.0.0.0/8
	// blocks external addresses come from.
	firstPublicOctet = 34
)

// assignAddress settles the IP and type fields of an address being reserved,
// the way compute.addresses.insert does. An EXTERNAL address (the default)
// gets a public IP and reads back addressType EXTERNAL with networkTier
// PREMIUM unless the caller chose a tier. An INTERNAL address in a subnetwork
// names the subnetwork by self link; the provider leases its IP there. Other
// INTERNAL addresses (a private services access range, for one) keep the
// provider's synthetic allocator.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) assignAddress(ctx context.Context, rp gcprest.ResourcePath, host, name string,
	body map[string]any,
) error {
	addrType, _ := body["addressType"].(string)
	if addrType == "" {
		addrType = addressTypeExternal
		body["addressType"] = addrType
	}

	ip, _ := body["address"].(string)

	if body["purpose"] == purposeVPCPeering && ip == "" {
		return h.assignPeeringRange(ctx, rp.Project, body)
	}

	if addrType == addressTypeExternal {
		if tier, _ := body["networkTier"].(string); tier == "" {
			body["networkTier"] = defaultNetworkTier
		}

		if ip == "" {
			body["address"] = h.publicIP(ctx, rp, name)
		}

		return nil
	}

	if subnetRef := internalSubnet(rp, body); subnetRef != "" {
		region, name := subnetRefParts(subnetRef, rp.ScopeName)
		body["subnetwork"] = gcprest.SelfLink(host, refProject(subnetRef, rp.Project), gcprest.ScopeRegions, region,
			resourceSubnetworks, name)
	}

	return nil
}

// internalSubnet is the subnetwork reference of an INTERNAL regional address,
// or "" for any other address.
//
//nolint:gocritic // rp is a request-scoped value
func internalSubnet(rp gcprest.ResourcePath, body map[string]any) string {
	addrType, _ := body["addressType"].(string)
	subnetRef, _ := body["subnetwork"].(string)

	if addrType != addressTypeInternal || rp.Scope != gcprest.ScopeRegions {
		return ""
	}

	return subnetRef
}

// lockAddressAlloc takes the project-wide range lock for a VPC_PEERING
// address, so concurrent reservations never share a range. Its unlock is a
// no-op for any other address.
func (h *Handler) lockAddressAlloc(body map[string]any) func() {
	if body["purpose"] != purposeVPCPeering {
		return func() {}
	}

	h.addrMu.Lock()

	return h.addrMu.Unlock
}

// subnetRefParts returns the region and name of a subnetwork reference,
// defaulting the region to fallback for a bare name.
func subnetRefParts(ref, fallback string) (region, name string) {
	parts := strings.Split(ref, "/")
	region, name = fallback, parts[len(parts)-1]

	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "regions" {
			region = parts[i+1]
		}
	}

	return region, name
}

// refProject returns the project a resource reference names, or fallback for
// a bare name or a relative reference with no project.
func refProject(ref, fallback string) string {
	if p := projectctx.FromPath(ref); p != "" {
		return p
	}

	return fallback
}

// subnetAddress is a reserved address held in a subnetwork, with the project
// that owns the address.
type subnetAddress struct {
	Name       string `json:"name"`
	Address    string `json:"address"`
	Subnetwork string `json:"subnetwork"`
	SelfLink   string `json:"selfLink"`
	project    string
}

// subnetAddresses returns the addresses reserved in a subnetwork. Every
// project is scanned, because a Shared VPC service project can reserve an
// address in a host project's subnet.
func (h *Handler) subnetAddresses(ctx context.Context, project, name, region string) []subnetAddress {
	var out []subnetAddress

	for _, raw := range h.addresses.list(ctx, "", region) {
		var a subnetAddress
		if json.Unmarshal(raw, &a) != nil || a.Subnetwork == "" || !subnetRefMatches(a.Subnetwork, name, region) {
			continue
		}

		a.project = refProject(a.SelfLink, project)
		if refProject(a.Subnetwork, a.project) == project {
			out = append(out, a)
		}
	}

	return out
}

// publicIP derives a stable public-looking IPv4 for an external address from
// its identity, in 34.0.0.0/8 or 35.0.0.0/8 where GCP's external addresses
// live, re-hashing past any IP another address of the project already holds.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) publicIP(ctx context.Context, rp gcprest.ResourcePath, name string) string {
	taken := map[string]bool{}

	for _, bodies := range h.addresses.allByScope(ctx, rp.Project) {
		for _, b := range bodies {
			taken[addressIP(b)] = true
		}
	}

	var ip string

	for attempt := 0; attempt < publicIPAttempts; attempt++ {
		f := fnv.New32a()
		_, _ = f.Write([]byte(rp.Project + "/" + scopeOf(rp) + "/" + name + "#" + strconv.Itoa(attempt)))

		const octetMod = 254

		v := f.Sum32()
		ip = strconv.Itoa(firstPublicOctet+int(v&1)) + "." + strconv.Itoa(int(v%octetMod)+1) + "." +
			strconv.Itoa(int((v>>8)%octetMod)+1) + "." + strconv.Itoa(int((v>>16)%octetMod)+1)

		if !taken[ip] {
			break
		}
	}

	return ip
}
