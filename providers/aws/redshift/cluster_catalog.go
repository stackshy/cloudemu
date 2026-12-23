package redshift

import "context"

const (
	clusterTypeSingleNode = "single-node"
	clusterTypeMultiNode  = "multi-node"
	catalogVersion        = "1.0"
	catalogFamily         = "redshift-1.0"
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

// ClusterVersion is an engine version a cluster can run.
type ClusterVersion struct {
	Version              string
	ParameterGroupFamily string
	Description          string
}

// OrderableClusterOption is a node type and cluster type that can be ordered.
type OrderableClusterOption struct {
	ClusterVersion    string
	ClusterType       string
	NodeType          string
	AvailabilityZones []string
}

// orderableNodeTypes lists the node types in the Redshift management guide and
// whether each can run as a single node.
//
//nolint:gochecknoglobals // static lookup table
var orderableNodeTypes = []struct {
	name       string
	singleNode bool
}{
	{"dc2.8xlarge", false},
	{"dc2.large", true},
	{nodeRA316XL, false},
	{nodeRA34XL, false},
	{nodeRA3Large, true},
	{nodeRA3XLPlus, true},
	{nodeRG12XL, false},
	{nodeRG4XL, false},
	{nodeRGLarge, true},
	{nodeRGXL, false},
}

// DescribeClusterVersions returns the engine versions that match both filters.
// Redshift has only one: 1.0.
func (*Mock) DescribeClusterVersions(_ context.Context, version, family string) ([]ClusterVersion, error) {
	if (version != "" && version != catalogVersion) || (family != "" && family != catalogFamily) {
		return []ClusterVersion{}, nil
	}

	return []ClusterVersion{{
		Version: catalogVersion, ParameterGroupFamily: catalogFamily, Description: catalogDescription,
	}}, nil
}

// DescribeOrderableClusterOptions returns the orderable options that match both
// filters. Each option lists the first three zones of the region.
func (m *Mock) DescribeOrderableClusterOptions(_ context.Context, version, nodeType string) ([]OrderableClusterOption, error) {
	out := []OrderableClusterOption{}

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
			out = append(out, OrderableClusterOption{
				ClusterVersion:    catalogVersion,
				ClusterType:       t,
				NodeType:          n.name,
				AvailabilityZones: []string{m.opts.Region + "a", m.opts.Region + "b", m.opts.Region + "c"},
			})
		}
	}

	return out, nil
}
