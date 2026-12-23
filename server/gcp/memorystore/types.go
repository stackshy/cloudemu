package memorystore

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	defaultRedisPort    = 6379
	defaultRedisVersion = "REDIS_6_X"
	defaultTier         = "BASIC"
	tierStandardHA      = "STANDARD_HA"
	defaultConnectMode  = "DIRECT_PEERING"
	defaultNetwork      = "default"
	defaultZoneSuffix   = "-a"
	defaultMemorySizeGb = 1
	// readReplicasEnabled is the readReplicasMode that makes Memorystore expose a
	// read endpoint (independent of tier).
	readReplicasEnabled = "READ_REPLICAS_ENABLED"
	// reservedPrefix marks tag keys that carry cloudemu-internal fields, not user
	// labels.
	reservedPrefix = "cloudemu:"
	// stateReady is Memorystore's terminal instance state; the mock provisions
	// synchronously so every instance reports READY.
	stateReady = "READY"
	// allLocations is the location wildcard: a List parent of
	// projects/{p}/locations/-/instances aggregates instances across every region
	// (each reported under its actual location), matching real Memorystore.
	allLocations = "-"
)

// instanceJSON mirrors the subset of google.golang.org/api/redis/v1 Instance
// the cache driver can populate. `name` is the full resource path
// (projects/{p}/locations/{l}/instances/{i}); `memorySizeGb` is required by the
// API surface so a stub default is emitted.
type instanceJSON struct {
	Name              string            `json:"name,omitempty"`
	DisplayName       string            `json:"displayName,omitempty"`
	Tier              string            `json:"tier,omitempty"`
	MemorySizeGb      int64             `json:"memorySizeGb,omitempty"`
	RedisVersion      string            `json:"redisVersion,omitempty"`
	State             string            `json:"state,omitempty"`
	Host              string            `json:"host,omitempty"`
	Port              int64             `json:"port,omitempty"`
	CreateTime        string            `json:"createTime,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	LocationID        string            `json:"locationId,omitempty"`
	AlternativeZone   string            `json:"alternativeLocationId,omitempty"`
	CurrentLocationID string            `json:"currentLocationId,omitempty"`
	ReservedIPRng     string            `json:"reservedIpRange,omitempty"`
	AuthorizedNetwork string            `json:"authorizedNetwork,omitempty"`
	ConnectMode       string            `json:"connectMode,omitempty"`
	ReadEndpoint      string            `json:"readEndpoint,omitempty"`
	ReadEndpointPort  int64             `json:"readEndpointPort,omitempty"`
	PersistenceIAMID  string            `json:"persistenceIamIdentity,omitempty"`
	RedisConfigs      map[string]string `json:"redisConfigs,omitempty"`
	AuthEnabled       bool              `json:"authEnabled,omitempty"`
	TransitEncryption string            `json:"transitEncryptionMode,omitempty"`
	ReplicaCount      int64             `json:"replicaCount,omitempty"`
	ReadReplicasMode  string            `json:"readReplicasMode,omitempty"`
	Nodes             []nodeJSON        `json:"nodes,omitempty"`

	MaintenancePolicy *maintenancePolicyJSON `json:"maintenancePolicy,omitempty"`
}

// listInstancesResponse mirrors redis/v1 ListInstancesResponse.
type listInstancesResponse struct {
	Instances     []instanceJSON `json:"instances,omitempty"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
}

// operationJSON mirrors google.longrunning.Operation. Mutating ops complete
// inline, so `done` is always true; `response` carries the resulting resource.
type operationJSON struct {
	Name     string          `json:"name"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Done     bool            `json:"done"`
	Response json.RawMessage `json:"response,omitempty"`
}

// instanceResourceName builds the full API resource name for an instance.
func instanceResourceName(project, location, instanceID string) string {
	return "projects/" + project + "/locations/" + location + "/instances/" + instanceID
}

// operationResourceName builds the full API resource name for an operation.
func operationResourceName(project, location, operationID string) string {
	return "projects/" + project + "/locations/" + location + "/operations/" + operationID
}

// resolveLocation returns the instance's stored region (the create-time location
// tag), falling back to the request-path location for instances created before
// the tag existed (or restored snapshots that predate it).
func resolveLocation(fallback string, tags map[string]string) string {
	if v := tags[locationTag]; v != "" {
		return v
	}

	return fallback
}

// instanceInScope reports whether an instance addressed by a project- and
// location-qualified name actually lives in that project and location. Real
// Memorystore names are unique per (project, location); the shared cache store is
// keyed on the bare instance id, so a Get/Patch/Delete for the right id but the
// wrong location or project must not resolve. A missing tag/scope (legacy or
// snapshot-restored) is treated as in-scope so old state stays reachable.
func instanceInScope(info *cachedriver.CacheInfo, project, location string) bool {
	if loc := info.Tags[locationTag]; loc != "" && loc != location {
		return false
	}

	if p := info.Scope.Project; p != "" && p != project {
		return false
	}

	return true
}

// shortInstanceID recovers the driver's map key (the short instance id) from a
// CacheInfo.Name. The Memorystore driver stamps info.Name as
// "projects/{p}/instances/{id}" (its own resource id, without a location
// segment) but keys the store on the bare {id}; that trailing segment is the
// key. Names without a "/" are returned unchanged.
func shortInstanceID(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}

	return name
}

// hostAndPort splits the driver's "host:port" endpoint into a host and a numeric
// port, defaulting to the standard Redis port when no ":port" suffix is present.
func hostAndPort(endpoint string) (string, int64) {
	if endpoint == "" {
		return "", defaultRedisPort
	}

	host := endpoint
	port := int64(defaultRedisPort)

	if i := strings.LastIndex(endpoint, ":"); i >= 0 {
		host = endpoint[:i]
		if p, err := strconv.ParseInt(endpoint[i+1:], 10, 64); err == nil {
			port = p
		}
	}

	return host, port
}

// toInstanceJSON converts a driver CacheInfo into its redis/v1 Instance shape.
// The wire `name` must be the full locations-scoped resource path, which the
// driver's CacheInfo.Name (which lacks the location segment) does not carry, so
// it is rebuilt from the request scope and the short instance id.
func toInstanceJSON(project, location, instanceID string, info *cachedriver.CacheInfo) instanceJSON {
	host, port := hostAndPort(info.Endpoint)

	tier := defaultTier
	if info.NodeType != "" {
		tier = info.NodeType
	}

	// The instance's true location is authoritative for the resource name and zone
	// (the request path may be a wildcard, or a scoping check that has already
	// passed). Legacy instances without the tag fall back to the request location.
	location = resolveLocation(location, info.Tags)
	zone := zoneForLocation(location, info.Tags[locationIDTag])
	standby := alternativeZone(location, zone, tier, info.Tags)
	spec := storedSpec(info)

	inst := instanceJSON{
		Name:              instanceResourceName(project, location, instanceID),
		DisplayName:       info.Tags[displayNameTag],
		Tier:              tier,
		MemorySizeGb:      int64(spec.MemorySizeGB),
		RedisVersion:      redisVersion(info),
		State:             stateOrReady(info.Status),
		Host:              host,
		Port:              port,
		CreateTime:        info.CreatedAt,
		Labels:            stripReservedTags(info.Tags),
		LocationID:        zone,
		AlternativeZone:   standby,
		CurrentLocationID: currentZone(zone, standby, info),
		ReservedIPRng:     info.Tags[reservedIPTag],
		AuthorizedNetwork: authorizedNetworkOrDefault(project, info.Tags[authorizedNetworkTag]),
		ConnectMode:       connectModeOrDefault(info.Tags[connectModeTag]),
		PersistenceIAMID:  persistenceIAMIdentity(project),
		RedisConfigs:      spec.RedisConfigs,
		AuthEnabled:       info.AuthTokenEnabled || boolFromTag(info.Tags[authEnabledTag]),
		TransitEncryption: info.Tags[transitEncryptionTag],
		ReplicaCount:      int64(spec.ReplicaCount),
		ReadReplicasMode:  spec.ReadReplicasMode,
		Nodes:             instanceNodes(zone, standby, spec.ReplicaCount),
		MaintenancePolicy: toPolicyJSON(info.MaintenancePolicy),
	}

	// The read endpoint is provided only when read replicas are enabled (matching
	// real Memorystore); tier alone does not expose it.
	if strings.EqualFold(inst.ReadReplicasMode, readReplicasEnabled) {
		inst.ReadEndpoint = readReplicaHost(host)
		inst.ReadEndpointPort = port
	}

	return inst
}

// redisVersion reports the instance's Redis version. Older snapshots kept it in
// a tag instead of EngineVersion.
func redisVersion(info *cachedriver.CacheInfo) string {
	if info.EngineVersion != "" {
		return info.EngineVersion
	}

	if v := info.Tags[redisVersionTag]; v != "" {
		return v
	}

	return defaultRedisVersion
}

// redisConfigsFromTags decodes the JSON-encoded redisConfigs map round-tripped
// through the reserved tag; a missing or malformed value yields no configs.
func redisConfigsFromTags(tags map[string]string) map[string]string {
	raw := tags[redisConfigsTag]
	if raw == "" {
		return nil
	}

	var cfg map[string]string
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil
	}

	return cfg
}

// boolFromTag parses a boolean reserved tag, treating any unparseable value as
// false.
func boolFromTag(v string) bool {
	b, _ := strconv.ParseBool(v)
	return b
}

// intFromTag parses an integer reserved tag, treating any unparseable value as
// zero.
func intFromTag(v string) int64 {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0
	}

	return n
}

// zoneForLocation resolves the instance's zone. Real Memorystore reports a zone
// (e.g. "us-central1-a") in locationId/currentLocationId, distinct from the
// region in the resource path; a create-time override round-trips, otherwise the
// region's first zone is used.
func zoneForLocation(region, override string) string {
	if override != "" {
		return override
	}

	return region + defaultZoneSuffix
}

// currentZone is the zone serving the primary: the standby zone after a
// failover.
func currentZone(zone, standby string, info *cachedriver.CacheInfo) string {
	if info.FailedOver && standby != "" {
		return standby
	}

	return zone
}

// authorizedNetworkOrDefault normalizes the instance's authorized VPC network to
// the full projects/{p}/global/networks/{n} form real Memorystore returns,
// defaulting to the "default" network when unspecified.
func authorizedNetworkOrDefault(project, network string) string {
	if network == "" {
		network = defaultNetwork
	}

	if strings.Contains(network, "/") {
		return network
	}

	return "projects/" + project + "/global/networks/" + network
}

// connectModeOrDefault defaults the connect mode to DIRECT_PEERING, as real
// Memorystore does when the field is omitted at create time.
func connectModeOrDefault(mode string) string {
	if mode == "" {
		return defaultConnectMode
	}

	return mode
}

// persistenceIAMIdentity returns the output-only service-account identity
// Memorystore uses for RDB persistence to Cloud Storage.
func persistenceIAMIdentity(project string) string {
	return "serviceAccount:" + project + "@cloud-redis.iam.gserviceaccount.com"
}

// readReplicaHost derives a distinct read-endpoint IP from the primary host by
// advancing the final octet, so a Standard-tier read endpoint differs from the
// primary host (as real Memorystore reports).
func readReplicaHost(host string) string {
	i := strings.LastIndex(host, ".")
	if i < 0 {
		return host
	}

	n, err := strconv.Atoi(host[i+1:])
	if err != nil {
		return host
	}

	return host[:i+1] + strconv.Itoa(n+1)
}

// Reserved tag keys carry GCP-specific fields the cache driver can't model, so
// they round-trip through the cache's tags.
const (
	memorySizeTag        = "cloudemu:gcpMemorySizeGb"
	redisVersionTag      = "cloudemu:gcpRedisVersion"
	displayNameTag       = "cloudemu:gcpDisplayName"
	reservedIPTag        = "cloudemu:gcpReservedIpRange"
	authorizedNetworkTag = "cloudemu:gcpAuthorizedNetwork"
	connectModeTag       = "cloudemu:gcpConnectMode"
	locationIDTag        = "cloudemu:gcpLocationId"
	redisConfigsTag      = "cloudemu:gcpRedisConfigs"
	authEnabledTag       = "cloudemu:gcpAuthEnabled" // read only, for older snapshots
	alternativeZoneTag   = "cloudemu:gcpAlternativeLocationId"
	transitEncryptionTag = "cloudemu:gcpTransitEncryptionMode"
	replicaCountTag      = "cloudemu:gcpReplicaCount"
	readReplicasModeTag  = "cloudemu:gcpReadReplicasMode"
	// locationTag records the region (the path's location segment) the instance was
	// created in, so Get/List scope by location and reconstruct the resource name
	// from the instance's true location rather than the request path. Real
	// Memorystore instance names are unique per (project, location).
	locationTag = "cloudemu:gcpLocation"
)

// fieldMask is the set of instance fields a PATCH updateMask selects. A nil mask
// (Create, or a PATCH with no updateMask) applies every field the body provides.
type fieldMask map[string]bool

// parseFieldMask parses an updateMask query value into a set of field paths. An
// empty value yields a nil mask, meaning "apply all provided fields". gcloud
// sends proto field names (memory_size_gb) and the client libraries send JSON
// names (memorySizeGb); both select the same field.
func parseFieldMask(raw string) fieldMask {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	m := make(fieldMask)

	for _, f := range strings.Split(raw, ",") {
		if f = strings.TrimSpace(f); f != "" {
			m[topLevelPolicy(jsonFieldName(f))] = true
		}
	}

	return m
}

// jsonFieldName turns a proto field path into its JSON name. The API reference
// also spells redisConfigs as redisConfig.
func jsonFieldName(path string) string {
	words := strings.Split(path, "_")
	for i := 1; i < len(words); i++ {
		if words[i] != "" {
			words[i] = strings.ToUpper(words[i][:1]) + words[i][1:]
		}
	}

	name := strings.Join(words, "")
	if name == "redisConfig" {
		return fieldRedisConfigs
	}

	return name
}

// has reports whether field is selected. A nil mask selects every field.
func (m fieldMask) has(field string) bool {
	return m == nil || m[field]
}

// explicit reports whether field is named in a non-nil mask. Unlike has, a nil
// mask is not treated as selecting the field: used where a nil mask must
// preserve the existing value (map whole-replace, clearing a scalar to its zero)
// rather than overwrite it from an omitted body field.
func (m fieldMask) explicit(field string) bool {
	return m != nil && m[field]
}

// mapFieldMode selects how a map-valued field (labels, redisConfigs) folds into
// the tag set.
type mapFieldMode int

const (
	// mapModePreserve leaves the existing value untouched (non-nil mask that omits
	// the field).
	mapModePreserve mapFieldMode = iota
	// mapModeMerge overlays the request value onto the existing one so unspecified
	// entries survive (nil mask: no updateMask).
	mapModeMerge
	// mapModeReplace whole-replaces the field with the request value so a removed
	// entry is cleared (field explicitly named in the mask).
	mapModeReplace
)

// mapMode resolves the fold mode for a map-valued field. A nil mask merges
// forward (preserving existing entries); an explicit mask whole-replaces; a
// non-nil mask that omits the field preserves it untouched.
func (m fieldMask) mapMode(field string) mapFieldMode {
	switch {
	case m == nil:
		return mapModeMerge
	case m[field]:
		return mapModeReplace
	default:
		return mapModePreserve
	}
}

// stringTagField pairs an updateMask field path with the reserved tag key and
// request value that back it, so simple string fields fold in via one loop.
type stringTagField struct {
	field string
	tag   string
	value string
}

// instanceTags folds the GCP-specific request fields into the tag map. A non-nil
// mask (PATCH updateMask) applies only its named fields, leaving the rest
// untouched, and whole-replaces the map fields it names so a removed entry
// disappears. A nil mask (Create, or a PATCH without updateMask) applies every
// provided field and MERGES the map fields forward, so unspecified labels /
// redisConfigs survive. A patch never touches the fields fixed at create.
func instanceTags(body *instanceJSON, existing map[string]string, mask fieldMask, patch bool) map[string]string {
	out := carryForwardTags(existing, mask)

	applyLabels(out, body, mask)
	applyStringTags(out, body, mask, patch)
	dropLegacySpecTags(out)

	if mask.explicit("authEnabled") {
		delete(out, authEnabledTag)
	}

	return out
}

// carryForwardTags copies existing tags forward, dropping user labels only for an
// explicit labels whole-replace; a nil mask merges forward, so existing labels
// must survive. Reserved keys always carry forward.
func carryForwardTags(existing map[string]string, mask fieldMask) map[string]string {
	out := make(map[string]string, len(existing)+1)
	dropLabels := mask.mapMode("labels") == mapModeReplace

	for k, v := range existing {
		if dropLabels && !strings.HasPrefix(k, reservedPrefix) {
			continue
		}

		out[k] = v
	}

	return out
}

// applyLabels overlays the request's labels. Merge and replace both overlay;
// replace additionally dropped the existing labels in carryForwardTags. Preserve
// applies nothing, leaving the carried-forward labels untouched. Reserved-prefix
// keys in user labels are ignored so they can never set or overwrite the
// cloudemu-internal tags (e.g. the location tag that scopes the instance).
func applyLabels(out map[string]string, body *instanceJSON, mask fieldMask) {
	if mask.mapMode("labels") == mapModePreserve {
		return
	}

	for k, v := range body.Labels {
		if strings.HasPrefix(k, reservedPrefix) { // don't let user labels overwrite reserved tags
			continue
		}

		out[k] = v
	}
}

// applyStringTags folds the simple string fields in, honoring the mask.
func applyStringTags(out map[string]string, body *instanceJSON, mask fieldMask, patch bool) {
	for _, f := range stringTagFields(body) {
		if patch && !updatableField(f.field) {
			continue
		}

		if mask.has(f.field) && f.value != "" {
			out[f.tag] = f.value
		}
	}
}

func stringTagFields(body *instanceJSON) []stringTagField {
	return []stringTagField{
		{fieldDisplayName, displayNameTag, body.DisplayName},
		{"reservedIpRange", reservedIPTag, body.ReservedIPRng},
		{"authorizedNetwork", authorizedNetworkTag, body.AuthorizedNetwork},
		{"connectMode", connectModeTag, body.ConnectMode},
		{"locationId", locationIDTag, body.LocationID},
		{"alternativeLocationId", alternativeZoneTag, body.AlternativeZone},
		{"transitEncryptionMode", transitEncryptionTag, body.TransitEncryption},
	}
}

// patchedAuth resolves the AUTH change a PATCH asks for. An explicit mask sets
// or clears it; with no mask an omitted false cannot be told from an intended
// one, so only true applies.
func patchedAuth(body *instanceJSON, mask fieldMask) *bool {
	if mask.explicit("authEnabled") || (mask == nil && body.AuthEnabled) {
		return &body.AuthEnabled
	}

	return nil
}

// stripReservedTags returns user labels without cloudemu-internal keys.
func stripReservedTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))

	for k, v := range in {
		if strings.HasPrefix(k, reservedPrefix) {
			continue
		}

		out[k] = v
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// stateOrReady maps the driver status onto Memorystore's state enum, defaulting
// to READY.
func stateOrReady(status string) string {
	if strings.EqualFold(status, "READY") || status == "" {
		return stateReady
	}

	return status
}

// emptyResponse is google.protobuf.Empty wrapped as an Any, a delete
// operation's response.
//
//nolint:gochecknoglobals // immutable wire constant
var emptyResponse = json.RawMessage(`{"@type":"type.googleapis.com/google.protobuf.Empty"}`)

// instanceResponseAny encodes inst as the google.protobuf.Any a create or
// update operation's response carries. The gapic Wait unpacks the response by
// its "@type", so without it the call fails with a mismatched message type.
//
//nolint:gocritic // instanceJSON is the response value, encoded once per operation.
func instanceResponseAny(inst instanceJSON) (json.RawMessage, error) {
	return json.Marshal(struct {
		Type string `json:"@type"`
		instanceJSON
	}{Type: "type.googleapis.com/google.cloud.redis.v1.Instance", instanceJSON: inst})
}

// operationMetadata is google.cloud.redis.v1.OperationMetadata as an Any.
func (h *Handler) operationMetadata(target, verb string) json.RawMessage {
	now := h.clock.Now().UTC().Format(time.RFC3339Nano)

	raw, err := json.Marshal(map[string]string{
		"@type":      "type.googleapis.com/google.cloud.redis.v1.OperationMetadata",
		"createTime": now,
		"endTime":    now,
		"target":     target,
		"verb":       verb,
		"apiVersion": "v1",
	})
	if err != nil {
		return nil
	}

	return raw
}

// writeOperation answers a mutation with a completed google.longrunning.Operation
// and records it with the shared LRO poller, so a client polling the returned
// name resolves the same done operation in the full server.
func (h *Handler) writeOperation(w http.ResponseWriter, rt *route, instanceID, verb string, resp json.RawMessage) {
	name := operationResourceName(rt.project, rt.location, opmeta.NewID(h.clock.Now()))
	meta := h.operationMetadata(instanceResourceName(rt.project, rt.location, instanceID), verb)

	h.ops.RegisterWithMetadata(name, resp, meta)

	gcprest.WriteJSON(w, http.StatusOK, operationJSON{Name: name, Metadata: meta, Done: true, Response: resp})
}

// writeInstanceOperation is writeOperation with the instance as the response.
func (h *Handler) writeInstanceOperation(
	w http.ResponseWriter, rt *route, instanceID, verb string, info *cachedriver.CacheInfo,
) {
	raw, err := instanceResponseAny(toInstanceJSON(rt.project, rt.location, instanceID, info))
	if err != nil {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", err.Error())
		return
	}

	h.writeOperation(w, rt, instanceID, verb, raw)
}

// lookup fetches the addressed instance, answering a miss in this project and
// location with the full resource name.
func (h *Handler) lookup(w http.ResponseWriter, r *http.Request, rt *route) (*cachedriver.CacheInfo, bool) {
	info, err := h.cache.GetCache(r.Context(), rt.name)
	if cerrors.IsNotFound(err) || (err == nil && !instanceInScope(info, rt.project, rt.location)) {
		writeInstanceNotFound(w, *rt)
		return nil, false
	}

	if err != nil {
		writeError(w, err)
		return nil, false
	}

	return info, true
}

// writeError maps a driver error to the Google shape. FAILED_PRECONDITION is a
// 400 on this API.
func writeError(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusBadRequest, "failedPrecondition", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}
