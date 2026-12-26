package alloydb_test

import (
	"context"
	"reflect"
	"testing"

	alloydb "google.golang.org/api/alloydb/v1"
)

func TestSDKUserDatabaseRolesRoundTrip(t *testing.T) {
	svc, ctx := newSDKClient(t), context.Background()
	users := svc.Projects.Locations.Clusters.Users
	cluster := newSettingsCluster(t, svc)
	name := cluster + "/users/u1"

	if _, err := users.Create(cluster, &alloydb.User{DatabaseRoles: []string{"alloydbsuperuser", "app"}}).
		UserId("u1").Context(ctx).Do(); err != nil {
		t.Fatalf("Users.Create: %v", err)
	}

	wantRoles := func(step string, want ...string) {
		t.Helper()

		got, err := users.Get(name).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Users.Get: %v", err)
		}

		if !reflect.DeepEqual(got.DatabaseRoles, want) {
			t.Errorf("%s: roles = %v, want %v", step, got.DatabaseRoles, want)
		}
	}

	wantRoles("create", "alloydbsuperuser", "app")

	for _, step := range []struct {
		name, mask string
		body       alloydb.User
		want       []string
	}{
		{"password only", "password", alloydb.User{Password: "new"}, []string{"alloydbsuperuser", "app"}},
		{"replace", "databaseRoles", alloydb.User{DatabaseRoles: []string{"reader"}}, []string{"reader"}},
		{"keep extra", "database_roles", alloydb.User{DatabaseRoles: []string{"app"}, KeepExtraRoles: true}, []string{"app", "reader"}},
		{"clear", "databaseRoles", alloydb.User{}, nil},
	} {
		if _, err := users.Patch(name, &step.body).UpdateMask(step.mask).Context(ctx).Do(); err != nil {
			t.Fatalf("%s: Users.Patch: %v", step.name, err)
		}

		wantRoles(step.name, step.want...)
	}
}
