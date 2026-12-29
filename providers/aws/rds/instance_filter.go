package rds

import (
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const filterEngine = "engine"

var _ rdsdriver.InstanceFinder = (*Mock)(nil)

// FindInstances returns the instances of ids, or all, that match every filter.
func (m *Mock) FindInstances(ctx context.Context, ids []string, filters map[string][]string) ([]rdsdriver.Instance, error) {
	for name := range filters {
		if _, known := instanceFilterField(&rdsdriver.Instance{}, name); !known {
			return nil, cerrors.New(cerrors.InvalidArgument, "Unrecognized RDS filter: "+name)
		}
	}

	insts, err := m.DescribeInstances(ctx, ids)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(insts, func(inst rdsdriver.Instance) bool {
		for name, values := range filters {
			if field, _ := instanceFilterField(&inst, name); !slices.Contains(values, field) {
				return true
			}
		}

		return false
	}), nil
}

// instanceFilterField returns the field a DescribeDBInstances filter selects.
// The Terraform provider polls by dbi-resource-id after a create.
func instanceFilterField(inst *rdsdriver.Instance, name string) (field string, known bool) {
	switch name {
	case "db-instance-id":
		return inst.ID, true
	case filterEngine:
		return inst.Engine, true
	case "db-cluster-id":
		return inst.ClusterID, true
	case "dbi-resource-id":
		return inst.DbiResourceID, true
	default:
		return "", false
	}
}
