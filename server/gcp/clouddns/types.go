package clouddns

import (
	"context"
	"hash/fnv"
	"math"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Reserved tag keys the dns driver's ZoneInfo does not model, so they
// round-trip through the zone's tags: the DNS suffix (dnsName) and the
// human-readable description. creationTimeTag is where zones saved before
// ZoneInfo.CreatedAt kept their RFC3339 creation time.
const (
	dnsNameTag      = dnsdriver.GCPDNSNameTag
	descriptionTag  = "cloudemu:gcpDescription"
	creationTimeTag = "cloudemu:gcpCreationTime"
)

// reservedTagCount is the number of reserved tags a zone create writes, used to
// size its tag map.
const reservedTagCount = 2

// Kind values Cloud DNS stamps on its resources; the SDK tolerates them being
// absent but real responses carry them, so we mirror the wire faithfully.
const (
	kindManagedZone            = "dns#managedZone"
	kindManagedZonesList       = "dns#managedZonesListResponse"
	kindResourceRecordSet      = "dns#resourceRecordSet"
	kindResourceRecordSetsList = "dns#resourceRecordSetsListResponse"
	kindChange                 = "dns#change"
	kindChangesList            = "dns#changesListResponse"
	kindOperation              = "dns#operation"
	kindDNSSECConfig           = "dns#managedZoneDnsSecConfig"
	kindDNSKeySpec             = "dns#dnsKeySpec"
	kindPrivateVisibility      = "dns#managedZonePrivateVisibilityConfig"
	kindVisibilityNetwork      = "dns#managedZonePrivateVisibilityConfigNetwork"
	kindForwardingConfig       = "dns#managedZoneForwardingConfig"
	kindForwardingTarget       = "dns#managedZoneForwardingConfigNameServerTarget"
	kindPeeringConfig          = "dns#managedZonePeeringConfig"
	kindPeeringTarget          = "dns#managedZonePeeringConfigTargetNetwork"
	kindCloudLoggingConfig     = "dns#managedZoneCloudLoggingConfig"
)

// changeStatusDone is the terminal state Cloud DNS reports once a change has
// propagated; our mock applies changes synchronously so every change is done.
const changeStatusDone = "done"

// operationStatusDone is the terminal state a managed-zone Operation reports;
// zone mutations apply synchronously so every operation is immediately done.
const operationStatusDone = "done"

// managedZoneJSON is the Cloud DNS ManagedZone resource. The SDK unmarshals
// `id` as a uint64 (via a `,string` tag), so it must serialize as a numeric
// string; see numericID for how the driver's zone-<uuid> id is folded down.
type managedZoneJSON struct {
	Kind         string            `json:"kind"`
	Name         string            `json:"name"`
	DNSName      string            `json:"dnsName,omitempty"`
	Description  string            `json:"description,omitempty"`
	ID           zoneID            `json:"id,omitempty"`
	Visibility   string            `json:"visibility,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	CreationTime string            `json:"creationTime,omitempty"`
	NameServers  []string          `json:"nameServers,omitempty"`
	// DnssecConfig and PrivateVisibilityConfig round-trip the GCP-only zone
	// settings the dns driver models as ZoneInfo.DNSSECConfig/VisibilityNetworks.
	DnssecConfig            *dnssecConfigJSON            `json:"dnssecConfig,omitempty"`
	PrivateVisibilityConfig *privateVisibilityConfigJSON `json:"privateVisibilityConfig,omitempty"`
	ForwardingConfig        *forwardingConfigJSON        `json:"forwardingConfig,omitempty"`
	PeeringConfig           *peeringConfigJSON           `json:"peeringConfig,omitempty"`
	CloudLoggingConfig      *cloudLoggingConfigJSON      `json:"cloudLoggingConfig,omitempty"`
}

// forwardingConfigJSON is the Cloud DNS ManagedZoneForwardingConfig resource.
type forwardingConfigJSON struct {
	Kind              string                 `json:"kind,omitempty"`
	TargetNameServers []forwardingTargetJSON `json:"targetNameServers,omitempty"`
}

// forwardingTargetJSON is one forwardingConfig.targetNameServers entry.
type forwardingTargetJSON struct {
	Kind           string `json:"kind,omitempty"`
	IPv4Address    string `json:"ipv4Address,omitempty"`
	ForwardingPath string `json:"forwardingPath,omitempty"`
}

// peeringConfigJSON is the Cloud DNS ManagedZonePeeringConfig resource.
type peeringConfigJSON struct {
	Kind          string             `json:"kind,omitempty"`
	TargetNetwork *peeringTargetJSON `json:"targetNetwork,omitempty"`
}

// peeringTargetJSON is peeringConfig.targetNetwork. deactivateTime is output
// only and set by Cloud DNS when the target network is deleted, so the
// emulator never sets it.
type peeringTargetJSON struct {
	Kind           string `json:"kind,omitempty"`
	NetworkURL     string `json:"networkUrl,omitempty"`
	DeactivateTime string `json:"deactivateTime,omitempty"`
}

// cloudLoggingConfigJSON is the Cloud DNS ManagedZoneCloudLoggingConfig.
type cloudLoggingConfigJSON struct {
	Kind          string `json:"kind,omitempty"`
	EnableLogging bool   `json:"enableLogging,omitempty"`
}

func forwardingToJSON(c *dnsdriver.ForwardingConfig) *forwardingConfigJSON {
	if c == nil {
		return nil
	}

	out := &forwardingConfigJSON{Kind: kindForwardingConfig}
	for _, t := range c.TargetNameServers {
		out.TargetNameServers = append(out.TargetNameServers, forwardingTargetJSON{
			Kind: kindForwardingTarget, IPv4Address: t.IPv4Address, ForwardingPath: t.ForwardingPath,
		})
	}

	return out
}

func forwardingFromJSON(j *forwardingConfigJSON) *dnsdriver.ForwardingConfig {
	if j == nil {
		return nil
	}

	out := &dnsdriver.ForwardingConfig{}
	for _, t := range j.TargetNameServers {
		out.TargetNameServers = append(out.TargetNameServers, dnsdriver.ForwardingTarget{
			IPv4Address: t.IPv4Address, ForwardingPath: t.ForwardingPath,
		})
	}

	return out
}

func peeringToJSON(c *dnsdriver.PeeringConfig) *peeringConfigJSON {
	if c == nil {
		return nil
	}

	return &peeringConfigJSON{
		Kind:          kindPeeringConfig,
		TargetNetwork: &peeringTargetJSON{Kind: kindPeeringTarget, NetworkURL: c.TargetNetworkURL},
	}
}

func peeringFromJSON(j *peeringConfigJSON) *dnsdriver.PeeringConfig {
	if j == nil {
		return nil
	}

	out := &dnsdriver.PeeringConfig{}
	if j.TargetNetwork != nil {
		out.TargetNetworkURL = j.TargetNetwork.NetworkURL
	}

	return out
}

// loggingToJSON always renders cloudLoggingConfig, as Cloud DNS does for every
// zone (enableLogging is omitted while false).
func loggingToJSON(c *dnsdriver.CloudLoggingConfig) *cloudLoggingConfigJSON {
	out := &cloudLoggingConfigJSON{Kind: kindCloudLoggingConfig}
	if c != nil {
		out.EnableLogging = c.EnableLogging
	}

	return out
}

func loggingFromJSON(j *cloudLoggingConfigJSON) *dnsdriver.CloudLoggingConfig {
	if j == nil {
		return nil
	}

	return &dnsdriver.CloudLoggingConfig{EnableLogging: j.EnableLogging}
}

// zoneID is the wire form of ManagedZone.id: emitted as a numeric string, but a
// request body may carry it as a JSON number or a string. Terraform's update
// sends back the number it read, so decoding must accept both.
type zoneID string

func (z *zoneID) UnmarshalJSON(b []byte) error {
	*z = zoneID(strings.Trim(string(b), `"`))

	return nil
}

// dnssecConfigJSON is the Cloud DNS ManagedZoneDnsSecConfig resource.
type dnssecConfigJSON struct {
	Kind            string           `json:"kind,omitempty"`
	State           string           `json:"state,omitempty"`
	NonExistence    string           `json:"nonExistence,omitempty"`
	DefaultKeySpecs []dnsKeySpecJSON `json:"defaultKeySpecs,omitempty"`
}

// dnsKeySpecJSON is one entry of dnssecConfig.defaultKeySpecs.
type dnsKeySpecJSON struct {
	Kind      string `json:"kind,omitempty"`
	Algorithm string `json:"algorithm,omitempty"`
	KeyLength int64  `json:"keyLength,omitempty"`
	KeyType   string `json:"keyType,omitempty"`
}

// privateVisibilityConfigJSON is the Cloud DNS
// ManagedZonePrivateVisibilityConfig resource (networks subset).
type privateVisibilityConfigJSON struct {
	Kind     string                  `json:"kind,omitempty"`
	Networks []visibilityNetworkJSON `json:"networks,omitempty"`
}

// visibilityNetworkJSON is one entry of privateVisibilityConfig.networks.
type visibilityNetworkJSON struct {
	Kind       string `json:"kind,omitempty"`
	NetworkURL string `json:"networkUrl,omitempty"`
}

// dnssecToJSON converts the driver's DNSSEC config to its wire form.
func dnssecToJSON(c *dnsdriver.DNSSECConfig) *dnssecConfigJSON {
	if c == nil {
		return nil
	}

	out := &dnssecConfigJSON{Kind: kindDNSSECConfig, State: c.State, NonExistence: c.NonExistence}

	for i := range c.DefaultKeySpecs {
		k := &c.DefaultKeySpecs[i]
		out.DefaultKeySpecs = append(out.DefaultKeySpecs, dnsKeySpecJSON{
			Kind: kindDNSKeySpec, Algorithm: k.Algorithm, KeyLength: int64(k.KeyLength), KeyType: k.KeyType,
		})
	}

	return out
}

// dnssecFromJSON converts a wire DNSSEC config to the driver's form.
func dnssecFromJSON(j *dnssecConfigJSON) *dnsdriver.DNSSECConfig {
	if j == nil {
		return nil
	}

	out := &dnsdriver.DNSSECConfig{State: j.State, NonExistence: j.NonExistence}

	for i := range j.DefaultKeySpecs {
		k := &j.DefaultKeySpecs[i]
		out.DefaultKeySpecs = append(out.DefaultKeySpecs, dnsdriver.DNSKeySpec{
			Algorithm: k.Algorithm, KeyLength: int(k.KeyLength), KeyType: k.KeyType,
		})
	}

	return out
}

// visibilityToJSON converts the driver's visibility networks to their wire form.
func visibilityToJSON(nets []dnsdriver.VisibilityNetwork) *privateVisibilityConfigJSON {
	if len(nets) == 0 {
		return nil
	}

	out := &privateVisibilityConfigJSON{Kind: kindPrivateVisibility}
	for i := range nets {
		out.Networks = append(out.Networks, visibilityNetworkJSON{
			Kind: kindVisibilityNetwork, NetworkURL: nets[i].NetworkURL,
		})
	}

	return out
}

// visibilityFromJSON converts a wire privateVisibilityConfig to the driver's
// visibility-network slice.
// A present config with no networks yields an empty, non-nil slice so an update
// clears the zone's networks.
func visibilityFromJSON(j *privateVisibilityConfigJSON) []dnsdriver.VisibilityNetwork {
	if j == nil {
		return nil
	}

	out := make([]dnsdriver.VisibilityNetwork, 0, len(j.Networks))
	for i := range j.Networks {
		out = append(out, dnsdriver.VisibilityNetwork{NetworkURL: j.Networks[i].NetworkURL})
	}

	return out
}

type managedZonesListResponse struct {
	Kind          string            `json:"kind"`
	ManagedZones  []managedZoneJSON `json:"managedZones"`
	NextPageToken string            `json:"nextPageToken,omitempty"`
}

// resourceRecordSetJSON is the Cloud DNS ResourceRecordSet resource.
type resourceRecordSetJSON struct {
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	TTL     int64    `json:"ttl"`
	Rrdatas []string `json:"rrdatas,omitempty"`

	RoutingPolicy *dnsdriver.RoutingPolicy `json:"routingPolicy,omitempty"`
}

type resourceRecordSetsListResponse struct {
	Kind          string                  `json:"kind"`
	Rrsets        []resourceRecordSetJSON `json:"rrsets"`
	NextPageToken string                  `json:"nextPageToken,omitempty"`
}

// changesListResponse is the Cloud DNS changes.list response.
type changesListResponse struct {
	Kind          string       `json:"kind"`
	Changes       []changeJSON `json:"changes"`
	NextPageToken string       `json:"nextPageToken,omitempty"`
}

// operationJSON is the Cloud DNS Operation resource, returned by
// managedZones.patch and managedZones.update. Zone mutations apply
// synchronously, so the operation is reported done immediately.
type operationJSON struct {
	Kind      string `json:"kind"`
	ID        string `json:"id,omitempty"`
	StartTime string `json:"startTime,omitempty"`
	Status    string `json:"status,omitempty"`
	Type      string `json:"type,omitempty"`
	User      string `json:"user,omitempty"`

	// ZoneContext carries the zone before and after the operation.
	ZoneContext *zoneContextJSON `json:"zoneContext,omitempty"`
}

// changeJSON is the Cloud DNS Change resource: a batch of record additions and
// deletions applied atomically.
type changeJSON struct {
	Kind      string                  `json:"kind"`
	ID        string                  `json:"id,omitempty"`
	Additions []resourceRecordSetJSON `json:"additions,omitempty"`
	Deletions []resourceRecordSetJSON `json:"deletions,omitempty"`
	Status    string                  `json:"status,omitempty"`
	StartTime string                  `json:"startTime,omitempty"`
}

// visibilityPrivate is the ManagedZone visibility of a private zone.
const (
	visibilityPrivate = "private"
	visibilityPublic  = "public"
)

// visibilityFor maps the driver's private flag to Cloud DNS visibility.
func visibilityFor(private bool) string {
	if private {
		return visibilityPrivate
	}

	return visibilityPublic
}

// privateFor is the inverse of visibilityFor.
func privateFor(visibility string) bool {
	return visibility == visibilityPrivate
}

// numericID folds the driver's zone-<uuid> id into a stable numeric string,
// which is what the SDK's uint64 `id` field requires on the wire.
//
// The fold is masked to 63 bits so the value always fits in a signed int64.
// Real Cloud DNS ids fit in int64, and Terraform's google provider reads
// managed_zone_id as an int (its flatten does strconv.ParseInt(id, 10, 64));
// a full-range uint64 that overflows int64 fails that parse and breaks the
// managed-zone read ("expected type 'int', got unconvertible type 'string'").
// Masking never yields 0 for a real zone id, but guard it so the id is always
// a non-zero value an SDK caller can treat as present.
func numericID(id string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))

	n := h.Sum64() & math.MaxInt64
	if n == 0 {
		n = 1
	}

	return strconv.FormatUint(n, 10)
}

// zoneCreationTime is the provider's creation time of the zone. A zone from an
// older snapshot carries it in the reserved tag instead.
func zoneCreationTime(info *dnsdriver.ZoneInfo) string {
	if info.CreatedAt.IsZero() {
		return info.Tags[creationTimeTag]
	}

	return info.CreatedAt.UTC().Format(time.RFC3339)
}

func toManagedZoneJSON(info *dnsdriver.ZoneInfo) managedZoneJSON {
	// dnsName is the DNS suffix (e.g. "example.com."), which the driver doesn't
	// model, so it's stashed in a reserved tag at create. Fall back to the zone
	// name only when absent.
	dnsName := info.Name
	if v, ok := info.Tags[dnsNameTag]; ok && v != "" {
		dnsName = v
	}

	return managedZoneJSON{
		Kind:         kindManagedZone,
		Name:         info.Name,
		ID:           zoneID(numericID(info.ID)),
		Visibility:   visibilityFor(info.Private),
		Labels:       stripReservedTags(info.Tags),
		DNSName:      dnsName,
		Description:  info.Tags[descriptionTag],
		CreationTime: zoneCreationTime(info),
		NameServers:  nameServersFor(info.ID),

		DnssecConfig:            dnssecToJSON(info.DNSSECConfig),
		PrivateVisibilityConfig: visibilityToJSON(info.VisibilityNetworks),
		ForwardingConfig:        forwardingToJSON(info.ForwardingConfig),
		PeeringConfig:           peeringToJSON(info.PeeringConfig),
		CloudLoggingConfig:      loggingToJSON(info.CloudLoggingConfig),
	}
}

// nsLetterCount is the number of ns-cloud-<letter> pools Cloud DNS draws from.
const nsLetterCount = 5

// nameServersPerZone is the number of authoritative name servers Cloud DNS
// assigns to every managed zone.
const nameServersPerZone = 4

// nameServersFor returns the four authoritative name servers Cloud DNS assigns
// to a zone, e.g. ns-cloud-e1.googledomains.com. … ns-cloud-e4.googledomains.com.
// Real Cloud DNS picks one of five letter pools (a-e) per zone; we derive it
// deterministically from the zone id so a given zone always reports the same
// delegation NS set on every create/get and in its apex NS record.
func nameServersFor(zoneID string) []string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(zoneID))
	letter := rune('a' + int(h.Sum32()%nsLetterCount))

	ns := make([]string, 0, nameServersPerZone)
	for i := 1; i <= nameServersPerZone; i++ {
		ns = append(ns, "ns-cloud-"+string(letter)+strconv.Itoa(i)+".googledomains.com.")
	}

	return ns
}

// stripReservedTags returns the user labels with cloudemu-internal keys removed.
func stripReservedTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))

	for k, v := range in {
		if strings.HasPrefix(k, "cloudemu:") {
			continue
		}

		out[k] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// apexTTL is the TTL Cloud DNS gives the auto-created apex SOA and NS records.
const apexTTL = 21600

// Apex record types.
const (
	typeNS  = "NS"
	typeSOA = "SOA"
)

// apexRecordConfigs returns the SOA and NS record sets Cloud DNS auto-creates at
// a new zone's apex (dnsName). The NS record advertises the zone's delegation
// name servers; the SOA names the first of them as primary.
func apexRecordConfigs(zoneID, dnsName string) []dnsdriver.RecordConfig {
	ns := nameServersFor(zoneID)
	soa := ns[0] + " cloud-dns-hostmaster.google.com. 1 21600 3600 259200 300"

	return []dnsdriver.RecordConfig{
		{ZoneID: zoneID, Name: dnsName, Type: typeNS, TTL: apexTTL, Values: ns},
		{ZoneID: zoneID, Name: dnsName, Type: typeSOA, TTL: apexTTL, Values: []string{soa}},
	}
}

func toRecordSetJSON(rec *dnsdriver.RecordInfo) resourceRecordSetJSON {
	return resourceRecordSetJSON{
		Kind:          kindResourceRecordSet,
		Name:          rec.Name,
		Type:          rec.Type,
		TTL:           int64(rec.TTL),
		Rrdatas:       rec.Values,
		RoutingPolicy: rec.RoutingPolicy,
	}
}

// resolveZoneID maps the SDK-facing {managedZone} URL segment to the driver's
// internal zone id by scanning the zone list. Cloud DNS accepts either the zone
// name or its numeric id there, so both are matched (the numeric id is the
// FNV-folded value this handler hands back as ManagedZone.Id). Returns NotFound
// if no zone matches.
func (h *Handler) resolveZoneID(ctx context.Context, project, nameOrID string) (string, error) {
	zones, err := h.dns.ListZones(ctx, scope.Scope{Project: project})
	if err != nil {
		return "", err
	}

	for i := range zones {
		if zones[i].Name == nameOrID || numericID(zones[i].ID) == nameOrID {
			return zones[i].ID, nil
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "managed zone %q not found", nameOrID)
}
