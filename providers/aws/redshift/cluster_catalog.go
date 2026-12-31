package redshift

import (
	"context"
	"slices"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	clusterTypeSingleNode = "single-node"
	clusterTypeMultiNode  = "multi-node"
	catalogVersion        = "1.0"
	catalogFamily         = "redshift-1.0"
	platformVPC           = "VPC" // the only platform clusters can be launched into
	catalogDescription    = "release db engine 1.0.54"
)

// Node types that can be ordered and reserved.
const (
	nodeRA316XL   = "ra3.16xlarge"
	nodeRA34XL    = "ra3.4xlarge"
	nodeRA3Large  = "ra3.large"
	nodeRA3XLPlus = "ra3.xlplus"
	nodeRG12XL    = "rg.12xlarge"
	nodeRG4XL     = "rg.4xlarge"
	nodeRGLarge   = "rg.large"
	nodeRGXL      = "rg.xlarge"
)

// maxNodesPerCluster is the largest node count of any node type.
const maxNodesPerCluster = 128

// nodeTypeInfo describes a node type that can be ordered.
type nodeTypeInfo struct {
	name       string
	singleNode bool // can run as a single node
	maxNodes   int  // the most nodes a cluster can reach, by create or resize
}

// orderableNodeTypes lists the node types in the Redshift management guide.
//
//nolint:gochecknoglobals // static lookup table
var orderableNodeTypes = []nodeTypeInfo{
	{"dc2.8xlarge", false, 128},
	{"dc2.large", true, 32},
	{nodeRA316XL, false, 128},
	{nodeRA34XL, false, 64},
	{nodeRA3Large, true, 16},
	{nodeRA3XLPlus, true, 32},
	{nodeRG12XL, false, 128},
	{nodeRG4XL, false, 64},
	{nodeRGLarge, true, 16},
	{nodeRGXL, false, 32},
}

func findNodeType(name string) (nodeTypeInfo, bool) {
	i := slices.IndexFunc(orderableNodeTypes, func(n nodeTypeInfo) bool { return n.name == name })
	if i < 0 {
		return nodeTypeInfo{}, false
	}

	return orderableNodeTypes[i], true
}

// DescribeClusterVersions returns the engine versions that match both filters.
// Redshift has only one: 1.0.
func (*Mock) DescribeClusterVersions(_ context.Context, version, family string) ([]rdbdriver.RedshiftClusterVersion, error) {
	if (version != "" && version != catalogVersion) || (family != "" && family != catalogFamily) {
		return []rdbdriver.RedshiftClusterVersion{}, nil
	}

	return []rdbdriver.RedshiftClusterVersion{{
		Version: catalogVersion, ParameterGroupFamily: catalogFamily, Description: catalogDescription,
	}}, nil
}

// DescribeOrderableClusterOptions returns the orderable options that match both
// filters. Each option lists the first three zones of the region.
func (m *Mock) DescribeOrderableClusterOptions(_ context.Context, version, nodeType string) ([]rdbdriver.RedshiftOrderableOption, error) {
	out := []rdbdriver.RedshiftOrderableOption{}

	if version != "" && version != catalogVersion {
		return out, nil
	}

	for _, n := range orderableNodeTypes {
		if nodeType != "" && nodeType != n.name {
			continue
		}

		types := []string{clusterTypeMultiNode}
		if n.singleNode {
			types = append(types, clusterTypeSingleNode)
		}

		for _, t := range types {
			out = append(out, rdbdriver.RedshiftOrderableOption{
				ClusterVersion:     catalogVersion,
				ClusterType:        t,
				NodeType:           n.name,
				AvailabilityZones:  []string{m.opts.Region + "a", m.opts.Region + "b", m.opts.Region + "c"},
				SupportedPlatforms: []string{platformVPC},
			})
		}
	}

	return out, nil
}
