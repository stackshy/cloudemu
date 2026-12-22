// Package cloudasset serves the GCP Cloud Asset Inventory v1 REST API
// against a *resourcediscovery.Engine.
//
// Filter syntax (documented subset of the real Cloud Asset filter
// expression):
//
//	service:storage.googleapis.com      service:compute.googleapis.com
//	assetType:storage.googleapis.com/Bucket
//	location:us-east1                    location:us-central1
//	labels.env:prod                      tags.env:prod
//
// Multiple terms are whitespace-separated and AND-composed. Unknown keys
// are tolerated and ignored (matches Cloud Asset's permissive behavior
// for unknown fields). Contradictory terms (two distinct services in the
// same query, or two values for the same label) flip ForceEmpty so the
// handler short-circuits to an empty result. A single resource cannot
// belong to two services or hold two values for one label, so the real
// API would also return zero rows.
package cloudasset

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// GCP service identifiers as they appear in Cloud Asset assetType strings.
const (
	gcpServiceCompute        = "compute.googleapis.com"
	gcpServiceStorage        = "storage.googleapis.com"
	gcpServiceFirestore      = "firestore.googleapis.com"
	gcpServiceCloudFunctions = "cloudfunctions.googleapis.com"
)

// Fully-qualified GCP asset type strings, used in both directions
// (parsing assetType filters AND emitting type in response rows).
const (
	atComputeInstance = "compute.googleapis.com/Instance"
	atComputeDisk     = "compute.googleapis.com/Disk"
	atComputeSnapshot = "compute.googleapis.com/Snapshot"
	atNetwork         = "compute.googleapis.com/Network"
	atSubnetwork      = "compute.googleapis.com/Subnetwork"
	atFirewall        = "compute.googleapis.com/Firewall"
	atStorageBucket   = "storage.googleapis.com/Bucket"
	atFirestoreDB     = "firestore.googleapis.com/Database"
	atFirestoreColl   = "firestore.googleapis.com/Collection"
	atCloudFunction   = "cloudfunctions.googleapis.com/Function"
	atCloudFunctionV1 = "cloudfunctions.googleapis.com/CloudFunction"
	atGKECluster      = "container.googleapis.com/Cluster"
	atGKENodePool     = "container.googleapis.com/NodePool"
	atCloudSQLInst    = "sqladmin.googleapis.com/Instance"
	atSecret          = "secretmanager.googleapis.com/Secret"
	atArtifactRepo    = "artifactregistry.googleapis.com/Repository"
	atPubSubSub       = "pubsub.googleapis.com/Subscription"
	atPubSubTopic     = "pubsub.googleapis.com/Topic"
	atDNSZone         = "dns.googleapis.com/ManagedZone"
	atLogBucket       = "logging.googleapis.com/LogBucket"
	atRedisInstance   = "redis.googleapis.com/Instance"
	atForwardingRule  = "compute.googleapis.com/ForwardingRule"
	atAlertPolicy     = "monitoring.googleapis.com/AlertPolicy"
	atServiceAccount  = "iam.googleapis.com/ServiceAccount"
	atIAMRole         = "iam.googleapis.com/Role"
	atRouter          = "compute.googleapis.com/Router"
	atRoute           = "compute.googleapis.com/Route"
	atVertexEndpoint  = "aiplatform.googleapis.com/Endpoint"
	atVertexDataset   = "aiplatform.googleapis.com/Dataset"
)

// Portable service identifiers as emitted by resourcediscovery walkers.
const (
	portableCompute      = "compute"
	portableNetworking   = "networking"
	portableStorage      = "storage"
	portableDatabase     = "database"
	portableServerless   = "serverless"
	portableKubernetes   = "kubernetes"
	portableRelationalDB = "relationaldb"
	portableSecrets      = "secrets"
	portableContainer    = "containerregistry"
	portableQueue        = "messagequeue"
	portableNotif        = "notification"
	portableDNS          = "dns"
	portableLogging      = "logging"
	portableCache        = "cache"
	portableLB           = "loadbalancer"
	portableMonitoring   = "monitoring"
	portableIAM          = "iam"
	portableVertexAI     = "aiplatform"
)

// parsedFilter is the result of filter parsing: an engine Query plus
// any caller-detected contradictions.
type parsedFilter struct {
	Query      resourcediscovery.Query
	ForceEmpty bool
	// Terms are the free-text words of the query; a result must contain each.
	Terms []string

	serviceSet bool
	typeSet    bool
	labelFirst map[string]string
}

// parseFilter converts a Cloud Asset filter expression into a Query.
// Empty filter returns a zero Query (matches all). Unknown tokens are
// silently ignored.
func parseFilter(expr string) parsedFilter {
	out := parsedFilter{}
	if strings.TrimSpace(expr) == "" {
		return out
	}

	for _, token := range strings.Fields(expr) {
		applyToken(&out, token)
	}

	return out
}

func applyToken(out *parsedFilter, token string) {
	key, val, ok := strings.Cut(token, ":")
	if !ok && !strings.ContainsAny(token, "=<>()") && token != "AND" && token != "OR" && token != "NOT" {
		out.Terms = append(out.Terms, strings.ToLower(strings.Trim(token, `"*`)))
		return
	}

	if !ok || val == "" {
		return
	}

	switch {
	case key == "service":
		applyService(out, val)
	case key == "assetType":
		applyAssetType(out, val)
	case key == "location":
		out.Query.Region = val
	case strings.HasPrefix(key, "labels."):
		addLabel(out, strings.TrimPrefix(key, "labels."), val)
	case strings.HasPrefix(key, "tags."):
		addLabel(out, strings.TrimPrefix(key, "tags."), val)
	}
}

func applyService(out *parsedFilter, service string) {
	if out.serviceSet {
		out.ForceEmpty = true
		return
	}

	out.serviceSet = true

	svc := gcpServiceToPortable(service)
	if svc == "" {
		return
	}

	newServices := expandPortableService(svc)

	// Cross-clause contradiction: if an earlier assetType: pinned a
	// narrower service set, a service: clause that doesn't overlap means
	// "this resource must belong to two different services", impossible,
	// so flag ForceEmpty.
	if out.typeSet && len(out.Query.Services) > 0 && !servicesIntersect(out.Query.Services, newServices) {
		out.ForceEmpty = true
		return
	}

	out.Query.Services = newServices
}

func applyAssetType(out *parsedFilter, assetType string) {
	if out.typeSet {
		out.ForceEmpty = true
		return
	}

	out.typeSet = true

	svc, typ := mapGCPAssetType(assetType)
	if svc != "" {
		newServices := []string{svc}

		// Cross-clause contradiction: same idea as applyService. If a
		// service: clause already narrowed Services and the new assetType
		// belongs to a different service, no resource can satisfy both.
		if out.serviceSet && len(out.Query.Services) > 0 && !servicesIntersect(out.Query.Services, newServices) {
			out.ForceEmpty = true
			return
		}

		out.Query.Services = newServices
	}

	if typ != "" {
		out.Query.Type = typ
	}
}

// servicesIntersect returns true when the two service-name sets share at
// least one element. Used by the cross-clause contradiction checks above.
func servicesIntersect(a, b []string) bool {
	set := make(map[string]struct{}, len(a))
	for _, s := range a {
		set[s] = struct{}{}
	}

	for _, s := range b {
		if _, ok := set[s]; ok {
			return true
		}
	}

	return false
}

func addLabel(out *parsedFilter, key, value string) {
	if prev, seen := out.labelFirst[key]; seen && prev != value {
		out.ForceEmpty = true
		return
	}

	if out.labelFirst == nil {
		out.labelFirst = make(map[string]string)
	}

	out.labelFirst[key] = value

	if out.Query.Tags == nil {
		out.Query.Tags = make(map[string]string)
	}

	out.Query.Tags[key] = value
}

// gcpServiceToPortable maps a GCP service name (storage.googleapis.com)
// to the portable service identifier. compute.googleapis.com is special:
// it spans both portable "compute" and "networking". The caller uses
// expandPortableService to get the right Services set.
func gcpServiceToPortable(service string) string {
	switch service {
	case gcpServiceCompute:
		// caller should expand
		return portableCompute
	case gcpServiceStorage:
		return portableStorage
	case gcpServiceFirestore:
		return portableDatabase
	case gcpServiceCloudFunctions:
		return portableServerless
	default:
		return ""
	}
}

// expandPortableService turns a portable service into the slice the engine
// matcher expects. compute.googleapis.com covers both VMs and networking
// resources in real GCP, so a service:compute.googleapis.com filter must
// match both portable services.
func expandPortableService(svc string) []string {
	if svc == portableCompute {
		return []string{portableCompute, portableNetworking}
	}

	return []string{svc}
}

// portableResourceType is a (service, type) pair in the portable vocabulary.
type portableResourceType struct{ service, typ string }

// gcpAssetToPortable maps a fully-qualified GCP asset type to the portable
// (service, type) pair the engine uses. A map lookup rather than a switch keeps
// gocyclo under the gate as the pairs grow.
var gcpAssetToPortable = map[string]portableResourceType{ //nolint:gochecknoglobals // static lookup table
	atComputeInstance: {portableCompute, "Instance"},
	atComputeDisk:     {portableCompute, "Volume"},
	atComputeSnapshot: {portableCompute, "Snapshot"},
	atNetwork:         {portableNetworking, "VPC"},
	atSubnetwork:      {portableNetworking, "Subnet"},
	atFirewall:        {portableNetworking, "SecurityGroup"},
	atStorageBucket:   {portableStorage, "Bucket"},
	atFirestoreDB:     {portableDatabase, "Table"},
	atFirestoreColl:   {portableDatabase, "Table"},
	atCloudFunction:   {portableServerless, "Function"},
	atCloudFunctionV1: {portableServerless, "Function"},
	atGKECluster:      {portableKubernetes, "Cluster"},
	atGKENodePool:     {portableKubernetes, "NodeGroup"},
	atCloudSQLInst:    {portableRelationalDB, "SqlInstance"},
	atSecret:          {portableSecrets, "Secret"},
	atArtifactRepo:    {portableContainer, "Repository"},
	atPubSubSub:       {portableQueue, "Queue"},
	atPubSubTopic:     {portableNotif, "Topic"},
	atDNSZone:         {portableDNS, "Zone"},
	atLogBucket:       {portableLogging, "LogGroup"},
	atRedisInstance:   {portableCache, "CacheCluster"},
	atForwardingRule:  {portableLB, "LoadBalancer"},
	atAlertPolicy:     {portableMonitoring, "Alarm"},
	atServiceAccount:  {portableIAM, "User"},
	atIAMRole:         {portableIAM, "Role"},
	atRouter:          {portableNetworking, "NatGateway"},
	atRoute:           {portableNetworking, "RouteTable"},
	atVertexEndpoint:  {portableVertexAI, "Endpoint"},
	atVertexDataset:   {portableVertexAI, "Dataset"},
}

// portableToGCPAssetTypeMap is the inverse of gcpAssetToPortable.
var portableToGCPAssetTypeMap = map[string]string{ //nolint:gochecknoglobals // static lookup table
	portableCompute + "/Instance":         atComputeInstance,
	portableCompute + "/Volume":           atComputeDisk,
	portableCompute + "/Snapshot":         atComputeSnapshot,
	portableNetworking + "/VPC":           atNetwork,
	portableNetworking + "/Subnet":        atSubnetwork,
	portableNetworking + "/SecurityGroup": atFirewall,
	portableStorage + "/Bucket":           atStorageBucket,
	portableDatabase + "/Table":           atFirestoreDB,
	portableServerless + "/Function":      atCloudFunction,
	portableKubernetes + "/Cluster":       atGKECluster,
	portableKubernetes + "/NodeGroup":     atGKENodePool,
	portableRelationalDB + "/SqlInstance": atCloudSQLInst,
	portableSecrets + "/Secret":           atSecret,
	portableContainer + "/Repository":     atArtifactRepo,
	portableQueue + "/Queue":              atPubSubSub,
	portableNotif + "/Topic":              atPubSubTopic,
	portableDNS + "/Zone":                 atDNSZone,
	portableLogging + "/LogGroup":         atLogBucket,
	portableCache + "/CacheCluster":       atRedisInstance,
	portableLB + "/LoadBalancer":          atForwardingRule,
	portableMonitoring + "/Alarm":         atAlertPolicy,
	portableIAM + "/User":                 atServiceAccount,
	portableIAM + "/Role":                 atIAMRole,
	portableNetworking + "/NatGateway":    atRouter,
	portableNetworking + "/RouteTable":    atRoute,
	portableVertexAI + "/Endpoint":        atVertexEndpoint,
	portableVertexAI + "/Dataset":         atVertexDataset,
}

// mapGCPAssetType translates a fully-qualified GCP asset type
// (compute.googleapis.com/Instance) to the portable (service, type) pair
// the engine uses. Returns ("", "") for unmapped types.
func mapGCPAssetType(assetType string) (service, typ string) {
	p := gcpAssetToPortable[assetType]
	return p.service, p.typ
}

// portableToGCPAssetType is the inverse: it turns the engine's (service,
// type) pair into the canonical GCP assetType string the API emits.
func portableToGCPAssetType(service, typ string) string {
	if at, ok := portableToGCPAssetTypeMap[service+"/"+typ]; ok {
		return at
	}

	return service + "/" + typ
}
