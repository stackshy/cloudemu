package redshift

import (
	"context"
	"errors"
	"fmt"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// TestResizeChecksNodes runs each size through ResizeCluster and ModifyCluster,
// which share the check.
func TestResizeChecksNodes(t *testing.T) {
	const (
		unsupported = "UnsupportedOptionFault"
		tooMany     = "NumberOfNodesPerClusterLimitExceeded"
		combination = "combination"
		invalid     = "invalid"
	)

	for _, tc := range []struct {
		fromType  string
		fromNodes int
		in        rdbdriver.RedshiftResizeInput
		want      string
	}{
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{NodeType: "bogus.large", NumberOfNodes: 500}, unsupported},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{NodeType: "bogus.large"}, unsupported},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{NodeType: "ra3.4xlarge", ClusterType: "single-node"}, unsupported},
		{"dc2.large", 1, rdbdriver.RedshiftResizeInput{NodeType: "ra3.4xlarge"}, unsupported},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{NumberOfNodes: 500}, tooMany},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{NumberOfNodes: 33}, tooMany},
		{"ra3.xlplus", 32, rdbdriver.RedshiftResizeInput{NodeType: "ra3.large"}, tooMany},
		{"ds2.xlarge", 2, rdbdriver.RedshiftResizeInput{NumberOfNodes: 129}, tooMany},
		{"ra3.xlplus", 1, rdbdriver.RedshiftResizeInput{ClusterType: "multi-node", NumberOfNodes: 1}, combination},
		{"ra3.xlplus", 1, rdbdriver.RedshiftResizeInput{ClusterType: "multi-node"}, combination},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{ClusterType: "single-node", NumberOfNodes: 2}, combination},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{ClusterType: "huge"}, invalid},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{NumberOfNodes: -1}, invalid},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{NumberOfNodes: 32}, ""},
		{"ra3.xlplus", 2, rdbdriver.RedshiftResizeInput{ClusterType: "single-node"}, ""},
		{"ra3.xlplus", 1, rdbdriver.RedshiftResizeInput{ClusterType: "multi-node", NumberOfNodes: 2}, ""},
		{"dc2.large", 2, rdbdriver.RedshiftResizeInput{NodeType: "dc2.8xlarge", NumberOfNodes: 4}, ""},
		// A cluster on a retired node type can still scale and move off it.
		{"ds2.xlarge", 2, rdbdriver.RedshiftResizeInput{NodeType: "ds2.xlarge", NumberOfNodes: 4}, ""},
		{"ds2.xlarge", 2, rdbdriver.RedshiftResizeInput{NodeType: "ra3.xlplus", NumberOfNodes: 4}, ""},
		{"", 2, rdbdriver.RedshiftResizeInput{NumberOfNodes: 4}, ""},
	} {
		for _, op := range []string{"resize", "modify"} {
			t.Run(fmt.Sprintf("%s/%s-%d/%+v", op, tc.fromType, tc.fromNodes, tc.in), func(t *testing.T) {
				m := newTestMock()
				ctx := context.Background()

				_, err := m.CreateCluster(ctx, driver.ClusterConfig{ID: "c1", NodeType: tc.fromType, NumberOfNodes: tc.fromNodes})
				requireNoError(t, err)

				if op == "resize" {
					tc.in.ClusterID = "c1"
					_, err = m.ResizeCluster(ctx, tc.in)
				} else {
					_, err = m.ModifyCluster(ctx, "c1", driver.ModifyInstanceInput{
						NodeType: tc.in.NodeType, NumberOfNodes: tc.in.NumberOfNodes, ClusterType: tc.in.ClusterType,
					})
				}

				assertEqual(t, tc.want, sizeErrorKind(err))

				got, derr := m.DescribeClusters(ctx, []string{"c1"})
				requireNoError(t, derr)

				if tc.want != "" && (got[0].NodeType != tc.fromType || got[0].NumberOfNodes != tc.fromNodes) {
					t.Fatalf("a refused resize changed the cluster to %s x%d", got[0].NodeType, got[0].NumberOfNodes)
				}
			})
		}
	}
}

func sizeErrorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case cerrors.ReasonOf(err) != "":
		return cerrors.ReasonOf(err)
	case errors.Is(err, driver.ErrInvalidParameterCombination):
		return "combination"
	case cerrors.IsInvalidArgument(err):
		return "invalid"
	default:
		return err.Error()
	}
}
