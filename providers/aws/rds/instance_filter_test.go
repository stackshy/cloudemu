package rds

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestFindInstances(t *testing.T) {
	m, ctx := newTestMock(), t.Context()

	for id, engine := range map[string]string{"one": "mysql", "two": "postgres", "three": "mysql"} {
		inst, err := m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: id, Engine: engine})
		mustCreate(t, inst, err)
	}

	for _, tc := range []struct {
		filters map[string][]string
		want    int
	}{
		{nil, 3},
		{map[string][]string{"engine": {"mysql"}}, 2},
		{map[string][]string{"engine": {"mysql", "postgres"}}, 3},
		{map[string][]string{"engine": {"mysql"}, "db-instance-id": {"one", "two"}}, 1},
		{map[string][]string{"db-cluster-id": {"none"}}, 0},
	} {
		if got, err := m.FindInstances(ctx, nil, tc.filters); err != nil || len(got) != tc.want {
			t.Errorf("%v: %d instances, %v, want %d", tc.filters, len(got), err, tc.want)
		}
	}

	_, err := m.FindInstances(ctx, []string{"none"}, map[string][]string{"color": {"red"}})
	if !cerrors.IsInvalidArgument(err) || cerrors.Message(err) != "Unrecognized RDS filter: color" {
		t.Errorf("err = %v, want the unknown filter", err)
	}
}
