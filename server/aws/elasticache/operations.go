package elasticache

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// optionalBool reads a boolean form flag, returning nil when the caller omitted
// it entirely so the backend can apply the real ElastiCache default rather than
// coercing an absent flag to false. A present but unparseable value is treated
// as false, matching how the query protocol coerces malformed booleans.
func optionalBool(form url.Values, key string) *bool {
	raw := form.Get(key)
	if raw == "" {
		return nil
	}

	b, err := strconv.ParseBool(raw)
	if err != nil {
		b = false
	}

	return &b
}

// optionalString reads a form value, returning nil when the caller omitted it
// so a modify leaves the stored value unchanged.
func optionalString(form url.Values, key string) *string {
	if !form.Has(key) {
		return nil
	}

	v := form.Get(key)

	return &v
}

func intOrZero(n *int) int {
	if n == nil {
		return 0
	}

	return *n
}

// parseTags parses ElastiCache-style Tags.Tag.N.{Key,Value} entries.
func parseTags(form url.Values) map[string]string {
	indices := awsquery.CollectIndices(form, "Tags.Tag")
	if len(indices) == 0 {
		return nil
	}

	out := make(map[string]string, len(indices))

	for _, n := range indices {
		base := "Tags.Tag." + strconv.Itoa(n)
		if k := form.Get(base + ".Key"); k != "" {
			out[k] = form.Get(base + ".Value")
		}
	}

	return out
}

func (h *Handler) createCacheCluster(w http.ResponseWriter, r *http.Request) {
	form := r.Form

	nodes, err := parsePositiveCount("NumCacheNodes", form.Get("NumCacheNodes"))
	if err != nil {
		writeErr(w, err)
		return
	}

	port, err := parseNodeCount("Port", form.Get("Port"))
	if err != nil {
		writeErr(w, err)
		return
	}

	retention, err := parseOptionalInt(form, "SnapshotRetentionLimit")
	if err != nil {
		writeErr(w, err)
		return
	}

	cfg := cachedriver.CacheConfig{
		Name:                    form.Get("CacheClusterId"),
		NodeType:                form.Get("CacheNodeType"),
		Engine:                  form.Get("Engine"),
		EngineVersion:           form.Get("EngineVersion"),
		AuthToken:               form.Get("AuthToken"),
		NumCacheNodes:           nodes,
		Port:                    port,
		SubnetGroupName:         form.Get("CacheSubnetGroupName"),
		ParameterGroupName:      form.Get("CacheParameterGroupName"),
		Tags:                    parseTags(form),
		SnapshotName:            form.Get("SnapshotName"),
		SnapshotArns:            awsquery.ListStrings(form, "SnapshotArns.SnapshotArn"),
		AutoMinorVersionUpgrade: optionalBool(form, "AutoMinorVersionUpgrade"),

		SecurityGroupIDs:           awsquery.ListStrings(form, "SecurityGroupIds.SecurityGroupId"),
		SnapshotRetentionLimit:     intOrZero(retention),
		SnapshotWindow:             form.Get("SnapshotWindow"),
		PreferredMaintenanceWindow: form.Get("PreferredMaintenanceWindow"),
	}

	info, err := h.cache.CreateCache(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createCacheClusterResponse{
		Xmlns:    Namespace,
		Result:   cacheClusterResult{CacheCluster: toCacheClusterXML(info)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// cacheModifier is the AWS-specific ModifyCacheCluster surface. It's not part
// of the portable Cache driver, so the handler type-asserts for it.
type cacheModifier interface {
	ModifyCache(ctx context.Context, cfg cachedriver.ModifyCacheConfig) (*cachedriver.CacheInfo, error)
}

func (h *Handler) modifyCacheCluster(w http.ResponseWriter, r *http.Request) {
	mod, ok := h.cache.(cacheModifier)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "ModifyCacheCluster not supported"))
		return
	}

	nodes, err := parsePositiveCount("NumCacheNodes", r.Form.Get("NumCacheNodes"))
	if err != nil {
		writeErr(w, err)
		return
	}

	retention, err := parseOptionalInt(r.Form, "SnapshotRetentionLimit")
	if err != nil {
		writeErr(w, err)
		return
	}

	info, err := mod.ModifyCache(r.Context(), cachedriver.ModifyCacheConfig{
		Name:                    r.Form.Get("CacheClusterId"),
		NodeType:                r.Form.Get("CacheNodeType"),
		EngineVersion:           r.Form.Get("EngineVersion"),
		NumCacheNodes:           nodes,
		AutoMinorVersionUpgrade: optionalBool(r.Form, "AutoMinorVersionUpgrade"),
		CacheNodeIDsToRemove:    awsquery.ListStrings(r.Form, "CacheNodeIdsToRemove.CacheNodeId"),

		SecurityGroupIDs:           awsquery.ListStrings(r.Form, "SecurityGroupIds.SecurityGroupId"),
		SnapshotRetentionLimit:     retention,
		SnapshotWindow:             optionalString(r.Form, "SnapshotWindow"),
		PreferredMaintenanceWindow: optionalString(r.Form, "PreferredMaintenanceWindow"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyCacheClusterResponse{
		Xmlns:    Namespace,
		Result:   cacheClusterResult{CacheCluster: toCacheClusterXML(info)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// cacheRebooter is the AWS-specific RebootCacheCluster surface. Like
// ModifyCache it is not part of the portable Cache driver, so the handler
// type-asserts for it.
type cacheRebooter interface {
	RebootCache(ctx context.Context, name string, nodeIDs ...string) (*cachedriver.CacheInfo, error)
}

func (h *Handler) rebootCacheCluster(w http.ResponseWriter, r *http.Request) {
	rebooter, ok := h.cache.(cacheRebooter)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "RebootCacheCluster not supported"))
		return
	}

	// CacheNodeIdsToReboot is required on the wire; the Go API treats an empty
	// list as every node.
	nodeIDs := awsquery.ListStrings(r.Form, "CacheNodeIdsToReboot.CacheNodeId")
	if len(nodeIDs) == 0 {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, codeMissingParameter,
			"The request must contain the parameter CacheNodeIdsToReboot"))

		return
	}

	info, err := rebooter.RebootCache(r.Context(), r.Form.Get("CacheClusterId"), nodeIDs...)
	if err != nil {
		writeErr(w, err)
		return
	}

	// Real ElastiCache reports the cluster as rebooting until the nodes cycle.
	rebooting := *info
	rebooting.Status = "rebooting cache cluster nodes"

	awsquery.WriteXMLResponse(w, rebootCacheClusterResponse{
		Xmlns:    Namespace,
		Result:   cacheClusterResult{CacheCluster: toCacheClusterXML(&rebooting)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) describeCacheClusters(w http.ResponseWriter, r *http.Request) {
	id := r.Form.Get("CacheClusterId")

	// DescribeCacheClusters with a CacheClusterId scopes to that one cluster;
	// without it, list them all.
	var infos []cachedriver.CacheInfo

	if id != "" {
		info, err := h.cache.GetCache(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}

		infos = []cachedriver.CacheInfo{*info}
	} else {
		all, err := h.cache.ListCaches(r.Context(), scope.Scope{})
		if err != nil {
			writeErr(w, err)
			return
		}

		infos = all
	}

	if flag := optionalBool(r.Form, "ShowCacheClustersNotInReplicationGroups"); flag != nil && *flag {
		infos = slices.DeleteFunc(infos, func(c cachedriver.CacheInfo) bool { return c.ReplicationGroupID != "" })
	}

	infos, marker, err := pageOf(r.Form, infos)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := cacheClustersXML{CacheCluster: make([]cacheClusterXML, 0, len(infos))}
	for i := range infos {
		cluster := toCacheClusterXML(&infos[i])
		if flag := optionalBool(r.Form, "ShowCacheNodeInfo"); flag == nil || !*flag {
			cluster.CacheNodes = nil
		}

		out.CacheCluster = append(out.CacheCluster, cluster)
	}

	awsquery.WriteXMLResponse(w, describeCacheClustersResponse{
		Xmlns:    Namespace,
		Result:   describeCacheClustersResult{CacheClusters: out, Marker: marker},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) deleteCacheCluster(w http.ResponseWriter, r *http.Request) {
	id := r.Form.Get("CacheClusterId")

	// DeleteCacheCluster echoes the cluster (now in the "deleting" state) back
	// in its response, so read it before removing it.
	info, err := h.cache.GetCache(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	if derr := h.cache.DeleteCache(r.Context(), id); derr != nil {
		writeErr(w, derr)
		return
	}

	last := *info
	last.Status = "deleting"

	awsquery.WriteXMLResponse(w, deleteCacheClusterResponse{
		Xmlns:    Namespace,
		Result:   cacheClusterResult{CacheCluster: toCacheClusterXML(&last)},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
