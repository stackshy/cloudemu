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
	api.PutHTPasswdProvider(uid, "dev", map[string]string{"alice": hash})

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
			api.PutHTPasswdProvider(uid, "other", map[string]string{"bob": "x"})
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
