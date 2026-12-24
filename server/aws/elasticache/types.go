package elasticache

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"

	ecprovider "github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// All ElastiCache query-protocol responses are wrapped in <FooResponse> with a
// <FooResult> child and a trailing <ResponseMetadata>. The structures below
// mirror the AWS-published XML closely enough that aws-sdk-go-v2's ElastiCache
// unmarshalers consume them without complaint.

const defaultRedisPort = 6379

// memcachedEngine is the ElastiCache engine name whose endpoint semantics differ
// from Redis/Valkey (single configuration endpoint on port 11211).
const memcachedEngine = "memcached"

// maxCacheNodesPerCluster is the real ElastiCache ceiling on nodes in a single
// cache cluster (Memcached allows up to 40; Redis is single-node). It bounds the
// per-node allocation when rendering the cluster's XML.
const maxCacheNodesPerCluster = 40

type responseMetadata struct {
	RequestID string `xml:"RequestId"`
}

type endpointXML struct {
	Address string `xml:"Address,omitempty"`
	Port    int    `xml:"Port,omitempty"`
}

// cacheNodeXML mirrors AWS's CacheNode. The SDK reads the per-node Endpoint to
// populate CacheCluster.CacheNodes[].Endpoint; that is where a single-node
// Redis cluster's connection address lives.
//
// CustomerAvailabilityZone is mandatory in practice: the Terraform AWS provider
// dereferences it unconditionally when flattening a cluster's nodes and aborts
// with "Unexpected nil pointer" if it is absent, so every emitted node must
// carry one. CacheNodeCreateTime is included for fidelity (real AWS always sets
// it) even though the provider does not validate it.
type cacheNodeXML struct {
	CacheNodeID              string       `xml:"CacheNodeId"`
	CacheNodeStatus          string       `xml:"CacheNodeStatus"`
	CacheNodeCreateTime      string       `xml:"CacheNodeCreateTime,omitempty"`
	Endpoint                 *endpointXML `xml:"Endpoint,omitempty"`
	CustomerAvailabilityZone string       `xml:"CustomerAvailabilityZone"`
}

type cacheNodesXML struct {
	CacheNode []cacheNodeXML `xml:"CacheNode,omitempty"`
}

// cacheClusterXML mirrors AWS's CacheCluster resource. Only the fields the
// cache driver can populate are emitted; the rest are omitted.
type cacheParameterGroupStatusXML struct {
	CacheParameterGroupName string `xml:"CacheParameterGroupName"`
	ParameterApplyStatus    string `xml:"ParameterApplyStatus"`
}

type cacheClusterXML struct {
	CacheClusterID           string                        `xml:"CacheClusterId"`
	CacheClusterStatus       string                        `xml:"CacheClusterStatus"`
	ReplicationGroupID       string                        `xml:"ReplicationGroupId,omitempty"`
	CacheSubnetGroupName     string                        `xml:"CacheSubnetGroupName,omitempty"`
	AutoMinorVersionUpgrade  bool                          `xml:"AutoMinorVersionUpgrade"`
	AtRestEncryptionEnabled  bool                          `xml:"AtRestEncryptionEnabled"`
	TransitEncryptionEnabled bool                          `xml:"TransitEncryptionEnabled"`
	AuthTokenEnabled         bool                          `xml:"AuthTokenEnabled"`
	CacheNodeType            string                        `xml:"CacheNodeType,omitempty"`
	Engine                   string                        `xml:"Engine,omitempty"`
	EngineVersion            string                        `xml:"EngineVersion,omitempty"`
	NumCacheNodes            int                           `xml:"NumCacheNodes,omitempty"`
	CacheClusterCreateAt     string                        `xml:"CacheClusterCreateTime,omitempty"`
	ARN                      string                        `xml:"ARN,omitempty"`
	CacheParameterGroup      *cacheParameterGroupStatusXML `xml:"CacheParameterGroup,omitempty"`
	ConfigurationEndpt       *endpointXML                  `xml:"ConfigurationEndpoint,omitempty"`
	CacheNodes               *cacheNodesXML                `xml:"CacheNodes,omitempty"`

	SecurityGroups             []securityGroupMembershipXML `xml:"SecurityGroups>member,omitempty"`
	SnapshotRetentionLimit     int                          `xml:"SnapshotRetentionLimit"`
	SnapshotWindow             string                       `xml:"SnapshotWindow,omitempty"`
	PreferredMaintenanceWindow string                       `xml:"PreferredMaintenanceWindow,omitempty"`
}

// securityGroupMembershipXML mirrors AWS's SecurityGroupMembership.
type securityGroupMembershipXML struct {
	SecurityGroupID string `xml:"SecurityGroupId"`
	Status          string `xml:"Status"`
}

// --- response envelopes, one per Action ---

type cacheClusterResult struct {
	CacheCluster cacheClusterXML `xml:"CacheCluster"`
}

type createCacheClusterResponse struct {
	XMLName  xml.Name           `xml:"CreateCacheClusterResponse"`
	Xmlns    string             `xml:"xmlns,attr"`
	Result   cacheClusterResult `xml:"CreateCacheClusterResult"`
	Metadata responseMetadata   `xml:"ResponseMetadata"`
}

type modifyCacheClusterResponse struct {
	XMLName  xml.Name           `xml:"ModifyCacheClusterResponse"`
	Xmlns    string             `xml:"xmlns,attr"`
	Result   cacheClusterResult `xml:"ModifyCacheClusterResult"`
	Metadata responseMetadata   `xml:"ResponseMetadata"`
}

type deleteCacheClusterResponse struct {
	XMLName  xml.Name           `xml:"DeleteCacheClusterResponse"`
	Xmlns    string             `xml:"xmlns,attr"`
	Result   cacheClusterResult `xml:"DeleteCacheClusterResult"`
	Metadata responseMetadata   `xml:"ResponseMetadata"`
}

type rebootCacheClusterResponse struct {
	XMLName  xml.Name           `xml:"RebootCacheClusterResponse"`
	Xmlns    string             `xml:"xmlns,attr"`
	Result   cacheClusterResult `xml:"RebootCacheClusterResult"`
	Metadata responseMetadata   `xml:"ResponseMetadata"`
}

type cacheClustersXML struct {
	CacheCluster []cacheClusterXML `xml:"CacheCluster,omitempty"`
}

type describeCacheClustersResult struct {
	Marker        string           `xml:"Marker,omitempty"`
	CacheClusters cacheClustersXML `xml:"CacheClusters"`
}

type describeCacheClustersResponse struct {
	XMLName  xml.Name                    `xml:"DescribeCacheClustersResponse"`
	Xmlns    string                      `xml:"xmlns,attr"`
	Result   describeCacheClustersResult `xml:"DescribeCacheClustersResult"`
	Metadata responseMetadata            `xml:"ResponseMetadata"`
}

// nodeSnapshotXML mirrors AWS's NodeSnapshot, the per-node backup record a
// caller reads to size a restore.
type nodeSnapshotXML struct {
	CacheNodeID         string `xml:"CacheNodeId,omitempty"`
	CacheNodeCreateTime string `xml:"CacheNodeCreateTime,omitempty"`
	SnapshotCreateTime  string `xml:"SnapshotCreateTime,omitempty"`
	CacheSize           string `xml:"CacheSize,omitempty"`
}

// snapshotXML mirrors AWS's Snapshot resource. Only the fields the cache driver
// can populate are emitted; the rest are omitted.
type snapshotXML struct {
	SnapshotName            string            `xml:"SnapshotName"`
	CacheClusterID          string            `xml:"CacheClusterId,omitempty"`
	ReplicationGroupID      string            `xml:"ReplicationGroupId,omitempty"`
	SnapshotStatus          string            `xml:"SnapshotStatus,omitempty"`
	SnapshotSource          string            `xml:"SnapshotSource,omitempty"`
	Engine                  string            `xml:"Engine,omitempty"`
	EngineVersion           string            `xml:"EngineVersion,omitempty"`
	CacheNodeType           string            `xml:"CacheNodeType,omitempty"`
	NumCacheNodes           int               `xml:"NumCacheNodes,omitempty"`
	Port                    int               `xml:"Port,omitempty"`
	CacheParameterGroupName string            `xml:"CacheParameterGroupName,omitempty"`
	SnapshotRetentionLimit  int               `xml:"SnapshotRetentionLimit,omitempty"`
	SnapshotWindow          string            `xml:"SnapshotWindow,omitempty"`
	ARN                     string            `xml:"ARN,omitempty"`
	NodeSnapshots           []nodeSnapshotXML `xml:"NodeSnapshots>NodeSnapshot,omitempty"`
}

type snapshotResult struct {
	Snapshot snapshotXML `xml:"Snapshot"`
}

type createSnapshotResponse struct {
	XMLName  xml.Name         `xml:"CreateSnapshotResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   snapshotResult   `xml:"CreateSnapshotResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type copySnapshotResponse struct {
	XMLName  xml.Name         `xml:"CopySnapshotResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   snapshotResult   `xml:"CopySnapshotResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type deleteSnapshotResponse struct {
	XMLName  xml.Name         `xml:"DeleteSnapshotResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   snapshotResult   `xml:"DeleteSnapshotResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type snapshotsListXML struct {
	Snapshot []snapshotXML `xml:"Snapshot,omitempty"`
}

type describeSnapshotsResult struct {
	Marker    string           `xml:"Marker,omitempty"`
	Snapshots snapshotsListXML `xml:"Snapshots"`
}

type describeSnapshotsResponse struct {
	XMLName  xml.Name                `xml:"DescribeSnapshotsResponse"`
	Xmlns    string                  `xml:"xmlns,attr"`
	Result   describeSnapshotsResult `xml:"DescribeSnapshotsResult"`
	Metadata responseMetadata        `xml:"ResponseMetadata"`
}

// toSnapshotXML converts a driver Snapshot into its ElastiCache XML shape.
func toSnapshotXML(s *cachedriver.Snapshot) snapshotXML {
	created := s.CreatedAt.UTC().Format("2006-01-02T15:04:05Z")

	return snapshotXML{
		SnapshotName:            s.Name,
		CacheClusterID:          s.CacheClusterID,
		ReplicationGroupID:      s.ReplicationGroupID,
		SnapshotStatus:          s.Status,
		SnapshotSource:          s.Source,
		Engine:                  s.Engine,
		EngineVersion:           s.EngineVersion,
		CacheNodeType:           s.NodeType,
		NumCacheNodes:           s.NumCacheNodes,
		Port:                    s.Port,
		CacheParameterGroupName: s.ParameterGroupName,
		SnapshotRetentionLimit:  s.RetentionLimit,
		SnapshotWindow:          s.SnapshotWindow,
		ARN:                     s.ARN,
		NodeSnapshots: []nodeSnapshotXML{{
			CacheNodeID:         "0001",
			CacheNodeCreateTime: created,
			SnapshotCreateTime:  created,
			CacheSize:           "0",
		}},
	}
}

// fallbackRegion is used when a cluster's ARN is missing or malformed and its
// region cannot be read; it is the AWS default region.
const fallbackRegion = "us-east-1"

// clusterAZ derives a plausible availability zone (the region's first AZ,
// "<region>a") for a node from the cluster's ARN
// (arn:aws:elasticache:<region>:<account>:...). The emulator does not model
// per-node AZ placement, but the field must be present and non-empty.
func clusterAZ(arn string) string {
	const regionField = 3

	region := fallbackRegion

	if parts := strings.Split(arn, ":"); len(parts) > regionField && parts[regionField] != "" {
		region = parts[regionField]
	}

	return region + "a"
}

// splitEndpoint separates the driver's "host:port" endpoint into an Address and
// Port. Falls back to the default Redis port when no ":port" suffix is present.
func splitEndpoint(endpoint string) *endpointXML {
	if endpoint == "" {
		return nil
	}

	host := endpoint
	port := defaultRedisPort

	if i := strings.LastIndex(endpoint, ":"); i >= 0 {
		host = endpoint[:i]
		if p, err := strconv.Atoi(endpoint[i+1:]); err == nil {
			port = p
		}
	}

	return &endpointXML{Address: host, Port: port}
}

// toCacheClusterXML converts a driver CacheInfo into its ElastiCache XML shape.
// A Memcached cluster reports NumCacheNodes nodes (Redis reports 1); a
// CacheNode carrying the endpoint is emitted per node. DescribeCacheClusters
// omits these nodes unless ShowCacheNodeInfo is true.
// cacheNodeIDAt is the id of the i-th (1-based) node: the stored id after a
// Memcached resize, else the default "0001".."NNNN" numbering.
func cacheNodeIDAt(info *cachedriver.CacheInfo, i, numNodes int) string {
	if len(info.CacheNodeIDs) == numNodes {
		return info.CacheNodeIDs[i-1]
	}

	return fmt.Sprintf("%04d", i)
}

func toCacheClusterXML(info *cachedriver.CacheInfo) cacheClusterXML {
	numNodes := info.NumCacheNodes
	if numNodes < 1 {
		numNodes = 1
	}

	// Defensive clamp to the real ElastiCache ceiling (Memcached tops out at 40
	// nodes; Redis reports 1). The stored count is validated on create, but bound
	// it here too so a tainted value can never drive an unbounded node list. The
	// node slice below gets no capacity hint for the same reason.
	if numNodes > maxCacheNodesPerCluster {
		numNodes = maxCacheNodesPerCluster
	}

	out := cacheClusterXML{
		CacheClusterID:           info.Name,
		CacheClusterStatus:       info.Status,
		ReplicationGroupID:       info.ReplicationGroupID,
		CacheSubnetGroupName:     info.SubnetGroupName,
		AutoMinorVersionUpgrade:  info.AutoMinorVersionUpgrade,
		AtRestEncryptionEnabled:  info.AtRestEncryptionEnabled,
		TransitEncryptionEnabled: info.TransitEncryptionEnabled,
		AuthTokenEnabled:         info.AuthTokenEnabled,
		CacheNodeType:            info.NodeType,
		Engine:                   info.Engine,
		EngineVersion:            info.EngineVersion,
		NumCacheNodes:            numNodes,
		CacheClusterCreateAt:     info.CreatedAt,
		ARN:                      info.ARN,

		SnapshotRetentionLimit:     info.SnapshotRetentionLimit,
		SnapshotWindow:             info.SnapshotWindow,
		PreferredMaintenanceWindow: info.PreferredMaintenanceWindow,
	}

	for _, id := range info.SecurityGroupIDs {
		out.SecurityGroups = append(out.SecurityGroups, securityGroupMembershipXML{SecurityGroupID: id, Status: "active"})
	}

	if info.Engine != "" {
		// A custom parameter group the caller attached is echoed verbatim;
		// otherwise report the engine family's default (default.<family>).
		paramGroup := info.ParameterGroupName
		if paramGroup == "" {
			paramGroup = ecprovider.DefaultParameterGroupName(info.Engine, info.EngineVersion)
		}

		out.CacheParameterGroup = &cacheParameterGroupStatusXML{
			CacheParameterGroupName: paramGroup,
			ParameterApplyStatus:    "in-sync",
		}
	}

	if ep := splitEndpoint(info.Endpoint); ep != nil {
		// ConfigurationEndpoint is a Memcached-only field in the real API (its
		// host always carries ".cfg"). Redis/Valkey clusters leave it nil and
		// expose their address through the per-node CacheNodes endpoint instead.
		if info.Engine == memcachedEngine {
			out.ConfigurationEndpt = ep
		}

		// Every node must carry a non-empty CustomerAvailabilityZone or the
		// Terraform provider aborts reading the cluster (see cacheNodeXML). The
		// emulator does not place nodes in specific AZs, so report the first AZ of
		// the cluster's region (region + "a"), which is what a single-AZ cluster
		// looks like to a client.
		az := clusterAZ(info.ARN)

		nodes := make([]cacheNodeXML, 0)
		for i := 1; i <= numNodes; i++ {
			nodes = append(nodes, cacheNodeXML{
				CacheNodeID:              cacheNodeIDAt(info, i, numNodes),
				CacheNodeStatus:          info.Status,
				CacheNodeCreateTime:      info.CreatedAt,
				Endpoint:                 ep,
				CustomerAvailabilityZone: az,
			})
		}

		out.CacheNodes = &cacheNodesXML{CacheNode: nodes}
	}

	return out
}
