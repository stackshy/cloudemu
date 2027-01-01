package alloydb

import (
	"context"
	"reflect"
	"testing"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func TestUserDatabaseRoles(t *testing.T) {
	m, ctx := newPolicyCluster(t), context.Background()
	sent := []string{"app", "reader"}

	u, err := m.CreateUser(ctx, rdsdriver.UserConfig{Instance: "c1", Name: "u1", DatabaseRoles: sent})
	requireNoError(t, err)

	sent[0], u.DatabaseRoles[1] = "caller mutation", "result mutation"

	for _, step := range []struct {
		name string
		cfg  rdsdriver.UserConfig
		want []string
	}{
		{"no change", rdsdriver.UserConfig{Password: "p"}, []string{"app", "reader"}},
		{"keep extra", rdsdriver.UserConfig{DatabaseRoles: []string{"admin", "app"}, KeepExtraRoles: true}, []string{"admin", "app", "reader"}},
		{"replace", rdsdriver.UserConfig{DatabaseRoles: []string{"app"}}, []string{"app"}},
		{"clear", rdsdriver.UserConfig{DatabaseRoles: []string{}}, nil},
	} {
		step.cfg.Instance, step.cfg.Name = "c1", "u1"

		_, err := m.UpdateUser(ctx, step.cfg)
		requireNoError(t, err)

		got, err := m.GetUser(ctx, "c1", "u1")
		requireNoError(t, err)

		if !reflect.DeepEqual(got.DatabaseRoles, step.want) {
			t.Errorf("%s: roles = %v, want %v", step.name, got.DatabaseRoles, step.want)
		}
	}
}
