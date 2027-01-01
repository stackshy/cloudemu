// Package elasticache implements the AWS ElastiCache query-protocol as a
// server.Handler. Point the real aws-sdk-go-v2 ElastiCache client at a Server
// registered with this handler and CacheCluster lifecycle operations
// (CreateCacheCluster / DescribeCacheClusters / DeleteCacheCluster) work
// against the in-memory cache driver.
//
// ElastiCache shares the AWS query wire shape with EC2, RDS, Redshift, and IAM
// (POST + form-encoded body, XML response). To keep dispatch unambiguous, this
// handler's route parses the form body once and only claims requests whose
// Action is one of the known ElastiCache operations. Verbs shared with other
// services (tags, snapshots, DescribeEvents) are claimed only when the request
// is meant for ElastiCache.
//
// Only the cluster/instance control plane is mapped here. The real ElastiCache
// SDK manages cache clusters, not the Redis data plane. The driver's Redis
// data-plane methods (Set/Get/Incr/…) have no cloud-SDK surface and are
// intentionally out of scope.
package elasticache

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// Namespace is the XML namespace for AWS ElastiCache responses.
const Namespace = "http://elasticache.amazonaws.com/doc/2015-02-02/"

// elastiCacheActions is the set of Action values this handler recognizes.
// The route uses it to decide whether to claim a request.
var elastiCacheActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"CreateCacheSubnetGroup":       {},
	"DescribeCacheSubnetGroups":    {},
	"DeleteCacheSubnetGroup":       {},
	"ModifyCacheSubnetGroup":       {},
	"CreateCacheCluster":           {},
	"DescribeCacheClusters":        {},
	"ModifyCacheCluster":           {},
	"DeleteCacheCluster":           {},
	"RebootCacheCluster":           {},
	"AddTagsToResource":            {},
	"ListTagsForResource":          {},
	"RemoveTagsFromResource":       {},
	"CreateCacheParameterGroup":    {},
	"DescribeCacheParameterGroups": {},
	"ModifyCacheParameterGroup":    {},
	"ResetCacheParameterGroup":     {},
	"DeleteCacheParameterGroup":    {},
	"DescribeCacheParameters":      {},
	"DescribeCacheEngineVersions":  {},
	"CreateReplicationGroup":       {},
	"DescribeReplicationGroups":    {},
	"ModifyReplicationGroup":       {},
	"IncreaseReplicaCount":         {},
	"DecreaseReplicaCount":         {},
	"DeleteReplicationGroup":       {},
	"CreateSnapshot":               {},
	"DescribeSnapshots":            {},
	"CopySnapshot":                 {},
	"DeleteSnapshot":               {},
	actionDescribeEvents:           {},
}

// sharedTagActions are the generic tag verbs ElastiCache shares with other
// query-protocol services on the same wire (RDS for all three; SNS also uses
// ListTagsForResource). The route claims them only when the SigV4 credential
// scope names "elasticache", otherwise they fall through to the owning handler.
var sharedTagActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"AddTagsToResource":      {},
	"ListTagsForResource":    {},
	"RemoveTagsFromResource": {},
}

// sharedSnapshotActions are the snapshot verbs whose Action names collide with
// EC2's EBS snapshots (CreateSnapshot / DescribeSnapshots) on the same query
// wire. The route claims them only when the SigV4 credential scope names
// "elasticache"; otherwise they fall through to the EC2 EBS handler.
var sharedSnapshotActions = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"CreateSnapshot":    {},
	"DescribeSnapshots": {},
	"CopySnapshot":      {},
	"DeleteSnapshot":    {},
}

// scopeElastiCache is the SigV4 credential-scope service name for ElastiCache.
const scopeElastiCache = "elasticache"

// Handler serves ElastiCache query-protocol requests against a cache driver.
type Handler struct {
	cache cachedriver.Cache
}

// New returns an ElastiCache handler backed by c.
func New(c cachedriver.Cache) *Handler {
	return &Handler{cache: c}
}

// Routes declares ElastiCache's query calls.
func (*Handler) Routes() []server.Route {
	routes := server.QueryRoutes(server.QueryAPI{SigningName: scopeElastiCache, Version: apiVersion}, claimsAction)

	return server.WithCodec(awsquery.Query(Namespace, errorTable()), routes)
}

// claimsAction reports whether a query call that names no service, only
// action, is ElastiCache's.
func claimsAction(action string) bool {
	if op, ok := extendedOps[action]; ok {
		return !op.scoped
	}

	// RDS and SNS have the tag verbs too, EC2 the snapshot verbs.
	_, served := elastiCacheActions[action]
	_, tag := sharedTagActions[action]
	_, snapshot := sharedSnapshotActions[action]

	return served && !tag && !snapshot
}

// ServeHTTP dispatches on Action. The query normalizer has parsed the form.
//
//nolint:gocyclo,funlen // one case per action; the flat dispatch switch grows with the surface and reads clearer than sub-routers.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Form.Get("Action") {
	case "CreateCacheSubnetGroup":
		h.createCacheSubnetGroup(w, r)
	case "DescribeCacheSubnetGroups":
		h.describeCacheSubnetGroups(w, r)
	case "DeleteCacheSubnetGroup":
		h.deleteCacheSubnetGroup(w, r)
	case "ModifyCacheSubnetGroup":
		h.modifyCacheSubnetGroup(w, r)
	case "CreateCacheCluster":
		h.createCacheCluster(w, r)
	case "ModifyCacheCluster":
		h.modifyCacheCluster(w, r)
	case "DescribeCacheClusters":
		h.describeCacheClusters(w, r)
	case "CreateReplicationGroup":
		h.createReplicationGroup(w, r)
	case "DescribeReplicationGroups":
		h.describeReplicationGroups(w, r)
	case "ModifyReplicationGroup":
		h.modifyReplicationGroup(w, r)
	case "IncreaseReplicaCount":
		h.increaseReplicaCount(w, r)
	case "DecreaseReplicaCount":
		h.decreaseReplicaCount(w, r)
	case "DeleteReplicationGroup":
		h.deleteReplicationGroup(w, r)
	case "DeleteCacheCluster":
		h.deleteCacheCluster(w, r)
	case "RebootCacheCluster":
		h.rebootCacheCluster(w, r)
	case "AddTagsToResource":
		h.addTagsToResource(w, r)
	case "ListTagsForResource":
		h.listTagsForResource(w, r)
	case "RemoveTagsFromResource":
		h.removeTagsFromResource(w, r)
	case "CreateCacheParameterGroup":
		h.createCacheParameterGroup(w, r)
	case "DescribeCacheParameterGroups":
		h.describeCacheParameterGroups(w, r)
	case "ModifyCacheParameterGroup":
		h.modifyCacheParameterGroup(w, r)
	case "ResetCacheParameterGroup":
		h.resetCacheParameterGroup(w, r)
	case "DescribeCacheParameters":
		h.describeCacheParameters(w, r)
	case "DeleteCacheParameterGroup":
		h.deleteCacheParameterGroup(w, r)
	case "DescribeCacheEngineVersions":
		h.describeCacheEngineVersions(w, r)
	case "CreateSnapshot":
		h.createSnapshot(w, r)
	case "DescribeSnapshots":
		h.describeSnapshots(w, r)
	case "CopySnapshot":
		h.copySnapshot(w, r)
	case "DeleteSnapshot":
		h.deleteSnapshot(w, r)
	case actionDescribeEvents:
		h.describeEvents(w, r)
	default:
		if op, ok := extendedOps[r.Form.Get("Action")]; ok {
			op.serve(h, w, r)
			return
		}

		writeErr(w, cerrors.New(cerrors.Unimplemented, "unknown ElastiCache action: "+r.Form.Get("Action")))
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return scopeElastiCache }

// IAMChecks names the IAM action of a request from the form Action that
// ServeHTTP dispatches on. An Action the handler does not know is authorized
// as such and then answered with InvalidAction, so nothing runs.
func (h *Handler) IAMChecks(r *http.Request, _ awsauthz.Scope) ([]awsauthz.Check, bool) {
	return awsauthz.QueryChecks(r, h.IAMService())
}
