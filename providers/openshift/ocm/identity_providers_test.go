package ocm

import (
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

// clusterWithAPI returns a mock with one cluster on a data plane, and the UID
// of the cluster there.
func clusterWithAPI(t *testing.T) (m *Mock, api *kubernetes.APIServer, id, uid string) {
	t.Helper()

	api = kubernetes.NewAPIServer()
	m = New(config.NewOptions())
	m.SetK8sAPI(api)

	c, err := m.CreateCluster(t.Context(), driver.ClusterInput{Name: "users"})
	if err != nil {
		t.Fatal(err)
	}

	return m, api, c.ID, m.k8sUIDs[c.ID]
}

func wantCode(t *testing.T, op string, err error, code cerrors.Code) {
	t.Helper()

	if cerrors.GetCode(err) != code {
		t.Errorf("%s = %v, want %s", op, err, code)
	}
}

// TestIdentityProviderReachesCluster: every change of the users of an htpasswd
// provider decides at once who may log in to the cluster.
func TestIdentityProviderReachesCluster(t *testing.T) {
	ctx := t.Context()
	m, api, id, uid := clusterWithAPI(t)

	logsIn := func(step, user, password string, want bool) {
		t.Helper()

		if _, ok := api.Login(uid, user, password); ok != want {
			t.Errorf("%s: login of %s = %v, want %v", step, user, ok, want)
		}
	}

	idp, err := m.CreateIdentityProvider(ctx, id, &driver.IdentityProviderInput{
		Name: "dev", Type: driver.TypeHTPasswd, Users: []driver.HTPasswdUserInput{{Username: "alice", Password: "one"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	logsIn("create", "alice", "one", true)
	logsIn("create", "alice", "two", false)

	bob, err := m.CreateHTPasswdUser(ctx, id, idp.ID, driver.HTPasswdUserInput{Username: "bob", Password: "one"})
	if err != nil {
		t.Fatal(err)
	}

	logsIn("add bob", "bob", "one", true)

	if _, err := m.UpdateHTPasswdUser(ctx, id, idp.ID, bob.ID, driver.HTPasswdUserInput{Password: "two"}); err != nil {
		t.Fatal(err)
	}

	logsIn("change bob", "bob", "one", false)
	logsIn("change bob", "bob", "two", true)

	if err := m.DeleteHTPasswdUser(ctx, id, idp.ID, bob.ID); err != nil {
		t.Fatal(err)
	}

	logsIn("delete bob", "bob", "two", false)
	logsIn("delete bob", "alice", "one", true)

	if err := m.DeleteIdentityProvider(ctx, id, idp.ID); err != nil {
		t.Fatal(err)
	}

	logsIn("delete the provider", "alice", "one", false)
}

// TestIdentityProviderErrors: names are unique, a missing cluster, provider or
// user is a 404, and a provider of another type has no htpasswd users.
func TestIdentityProviderErrors(t *testing.T) {
	ctx := t.Context()
	m, _, id, _ := clusterWithAPI(t)

	github := &driver.IdentityProviderInput{
		Name: "gh", Type: "GithubIdentityProvider", Settings: map[string]json.RawMessage{"github": json.RawMessage(`{"client_id":"c"}`)},
	}

	idp, err := m.CreateIdentityProvider(ctx, id, github)
	if err != nil || idp.MappingMethod != "claim" {
		t.Fatalf("create = %+v, %v", idp, err)
	}

	alice := driver.HTPasswdUserInput{Username: "alice", Password: "p"}

	_, err = m.CreateIdentityProvider(ctx, id, github)
	wantCode(t, "same name", err, cerrors.AlreadyExists)
	_, err = m.CreateIdentityProvider(ctx, "none", github)
	wantCode(t, "missing cluster", err, cerrors.NotFound)
	_, err = m.CreateIdentityProvider(ctx, id, &driver.IdentityProviderInput{Name: "x"})
	wantCode(t, "no type", err, cerrors.InvalidArgument)
	_, err = m.CreateIdentityProvider(ctx, id, &driver.IdentityProviderInput{Name: "x", Type: "Nonsense"})
	wantCode(t, "unknown type", err, cerrors.InvalidArgument)
	_, err = m.CreateIdentityProvider(ctx, id, &driver.IdentityProviderInput{Name: "x", Type: driver.TypeHTPasswd, MappingMethod: "steal"})
	wantCode(t, "unknown mapping method", err, cerrors.InvalidArgument)
	_, err = m.CreateIdentityProvider(ctx, id, &driver.IdentityProviderInput{
		Name: "twice", Type: driver.TypeHTPasswd, Users: []driver.HTPasswdUserInput{alice, alice},
	})
	wantCode(t, "a user twice", err, cerrors.AlreadyExists)
	_, err = m.GetIdentityProvider(ctx, id, "none")
	wantCode(t, "get", err, cerrors.NotFound)
	_, err = m.ListIdentityProviders(ctx, "none")
	wantCode(t, "list", err, cerrors.NotFound)
	_, err = m.CreateHTPasswdUser(ctx, id, idp.ID, alice)
	wantCode(t, "user of a GitHub provider", err, cerrors.InvalidArgument)

	dev, err := m.CreateIdentityProvider(ctx, id, &driver.IdentityProviderInput{Name: "dev", Type: driver.TypeHTPasswd})
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []driver.HTPasswdUserInput{{Password: "p"}, {Username: "a:b", Password: "p"}, {Username: "a"}} {
		_, err = m.CreateHTPasswdUser(ctx, id, dev.ID, bad)
		wantCode(t, "user "+bad.Username, err, cerrors.InvalidArgument)
	}

	_, err = m.GetHTPasswdUser(ctx, id, dev.ID, "none")
	wantCode(t, "get user", err, cerrors.NotFound)
	wantCode(t, "delete user", m.DeleteHTPasswdUser(ctx, id, dev.ID, "none"), cerrors.NotFound)

	state, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := New(config.NewOptions())
	if err := restored.Restore(ctx, state); err != nil {
		t.Fatal(err)
	}

	if all, err := restored.ListIdentityProviders(ctx, id); err != nil || len(all) != 2 {
		t.Errorf("after a restore = %v, %v, want both providers", all, err)
	}

	if err := m.DeleteCluster(ctx, id); err != nil {
		t.Fatal(err)
	}

	if n := m.idps.Len(); n != 0 {
		t.Errorf("%d providers outlive their cluster", n)
	}
}
