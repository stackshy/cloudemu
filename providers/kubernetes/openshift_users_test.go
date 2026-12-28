package kubernetes

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// openShiftWithUser returns a cluster whose htpasswd provider "dev" has the user
// alice with the password "right".
func openShiftWithUser(t *testing.T) (*APIServer, string) {
	t.Helper()

	hash, err := HashPassword("right")
	if err != nil {
		t.Fatal(err)
	}

	api := NewAPIServer()
	uid, _ := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)
	api.PutHTPasswdProvider(uid, "dev", "", map[string]string{"alice": hash})

	return api, uid
}

// TestHtpasswdUserLogin: only the right password of a user of an htpasswd
// provider logs in, the login makes the User and the Identity, and all of it
// survives a restore.
func TestHtpasswdUserLogin(t *testing.T) {
	api, uid := openShiftWithUser(t)

	for _, bad := range [][2]string{{"alice", "wrong"}, {"alice", ""}, {"bob", "right"}, {"", ""}, {"kubeadmin", "right"}} {
		if token, ok := api.Login(uid, bad[0], bad[1]); ok || token != "" {
			t.Errorf("%q logged in with %q", bad[0], bad[1])
		}
	}

	if _, ok := api.Login("none", "alice", "right"); ok {
		t.Error("a login to an unknown cluster worked")
	}

	token, ok := api.Login(uid, "alice", "right")
	if !ok || api.OAuthTokenUser(uid, token) != "alice" {
		t.Fatalf("login = %q, %v", token, ok)
	}

	cs := api.Lookup(uid)
	if cs.reg.getStore(apiGroupOSUser, "v1", resourceUsers).items[objKey("", "alice")] == nil ||
		cs.reg.getStore(apiGroupOSUser, "v1", resourceIdentities).items[objKey("", "dev:alice")] == nil {
		t.Error("the login made no User or no Identity")
	}

	state, err := snapshottest.Take(t.Context(), api, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := NewAPIServer()
	if err := restored.Restore(t.Context(), state); err != nil {
		t.Fatal(err)
	}

	if _, ok := restored.Login(uid, "alice", "right"); !ok {
		t.Error("the user cannot log in after a restore")
	}

	api.DeleteIdentityProvider(uid, "dev")

	if _, ok := api.Login(uid, "alice", "right"); ok {
		t.Error("the user logs in without the identity provider")
	}
}

// TestKubeadminSecretDeleted: kubeadmin logs in until its Secret is deleted, as
// the documentation tells an administrator to remove the user.
func TestKubeadminSecretDeleted(t *testing.T) {
	api := NewAPIServer()
	uid, cs := api.RegisterClusterWithFlavor(k8sdriver.FlavorOpenShift)

	if _, ok := api.Login(uid, kubeadminUser, ""); ok {
		t.Error("kubeadmin logs in to a cluster that has none")
	}

	api.SetKubeadminPassword(uid, "right")

	if _, ok := api.Login(uid, kubeadminUser, "wrong"); ok {
		t.Error("kubeadmin logs in with a wrong password")
	}

	if _, ok := api.Login(uid, kubeadminUser, "right"); !ok {
		t.Error("kubeadmin cannot log in")
	}

	if n := len(cs.reg.getStore(apiGroupOSUser, "v1", resourceUsers).items); n != 0 {
		t.Errorf("%d User objects, want none for kubeadmin", n)
	}

	if _, err := api.Do(t.Context(), uid, Request{
		Verb: VerbDelete, Version: "v1", Resource: resourceSecrets, Namespace: kubeadminNamespace, Name: kubeadminUser,
	}); err != nil {
		t.Fatal(err)
	}

	if _, ok := api.Login(uid, kubeadminUser, "right"); ok {
		t.Error("kubeadmin logs in without its Secret")
	}
}

// TestLoginDuringChangesRace: logins and changes of the users run side by side.
func TestLoginDuringChangesRace(t *testing.T) {
	api, uid := openShiftWithUser(t)
	done := make(chan struct{})

	go func() {
		defer close(done)

		for range 20 {
			api.PutHTPasswdProvider(uid, "other", "", map[string]string{"bob": "x"})
			api.DeleteIdentityProvider(uid, "other")
		}
	}()

	for range 5 {
		if _, ok := api.Login(uid, "alice", "right"); !ok {
			t.Error("alice cannot log in while another provider changes")
		}
	}

	<-done
}

// TestLoginMappingMethod: two htpasswd providers know a user alice. The mapping
// method of the second one says which User its alice becomes, if any.
func TestLoginMappingMethod(t *testing.T) {
	hash, err := HashPassword("other")
	if err != nil {
		t.Fatal(err)
	}

	for method, want := range map[string]string{
		"": "", mappingClaim: "", mappingLookup: "", mappingAdd: "alice", mappingGenerate: "alice2",
	} {
		t.Run(method, func(t *testing.T) {
			api, uid := openShiftWithUser(t)
			api.PutHTPasswdProvider(uid, "second", method, map[string]string{"alice": hash})

			if token, _ := api.Login(uid, "alice", "right"); api.OAuthTokenUser(uid, token) != "alice" {
				t.Fatal("alice of the first provider cannot log in")
			}

			for _, when := range []string{"first", "second"} {
				token, ok := api.Login(uid, "alice", "other")
				if got := api.OAuthTokenUser(uid, token); got != want || ok != (want != "") {
					t.Errorf("%s login of the other alice = %q, %v, want %q", when, got, ok, want)
				}
			}

			if token, _ := api.Login(uid, "alice", "right"); api.OAuthTokenUser(uid, token) != "alice" {
				t.Error("alice of the first provider lost her User")
			}
		})
	}
}

// TestLoginNeedsUserOfIdentity: a login is refused once the User of its
// Identity is gone, and works again when the Identity is deleted too.
func TestLoginNeedsUserOfIdentity(t *testing.T) {
	api, uid := openShiftWithUser(t)

	if _, ok := api.Login(uid, "alice", "right"); !ok {
		t.Fatal("alice cannot log in")
	}

	for _, step := range []struct {
		resource, name string
		login          bool
	}{{resourceUsers, "alice", false}, {resourceIdentities, "dev:alice", true}} {
		if _, err := api.Do(t.Context(), uid, Request{
			Verb: VerbDelete, Group: apiGroupOSUser, Version: "v1", Resource: step.resource, Name: step.name,
		}); err != nil {
			t.Fatal(err)
		}

		if _, ok := api.Login(uid, "alice", "right"); ok != step.login {
			t.Errorf("login without %s %s = %v, want %v", step.resource, step.name, ok, step.login)
		}
	}
}
