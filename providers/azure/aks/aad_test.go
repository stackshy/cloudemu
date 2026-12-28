package aks

import (
	"context"
	"slices"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/services/aks/driver"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

func putAADCluster(t *testing.T, m *Mock, change func(*driver.ClusterInput)) *driver.ManagedCluster {
	t.Helper()

	in := driver.ClusterInput{Subscription: "sub-1", ResourceGroup: "rg-1", Name: "c1", Location: "eastus"}
	if change != nil {
		change(&in)
	}

	c, err := m.CreateOrUpdateCluster(context.Background(), in)
	if err != nil {
		t.Fatalf("CreateOrUpdateCluster: %v", err)
	}

	return c
}

func boolPtr(b bool) *bool { return &b }

func wantAAD(t *testing.T, what string, got *driver.ManagedCluster, tenant string, noLocal bool, groups ...string) {
	t.Helper()

	p := got.AADProfile
	if p == nil {
		t.Fatalf("%s: no Entra profile", what)
	}

	if !p.Managed || p.TenantID != tenant || !slices.Equal(p.AdminGroupObjectIDs, groups) || got.DisableLocalAccounts != noLocal {
		t.Errorf("%s: %+v, local accounts disabled %v", what, *p, got.DisableLocalAccounts)
	}
}

func TestAADProfileStoredAndUpdated(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	api := kubernetes.NewAPIServer()
	m.SetK8sAPI(api)

	if c := putAADCluster(t, m, nil); c.AADProfile != nil || c.DisableLocalAccounts {
		t.Errorf("a plain cluster has %+v, %v", c.AADProfile, c.DisableLocalAccounts)
	}

	in := driver.ClusterInput{ResourceGroup: "rg-1", Name: "c1", Location: "westus", DisableLocalAccounts: boolPtr(true)}
	if _, err := m.CreateOrUpdateCluster(ctx, in); !cerrors.IsInvalidArgument(err) {
		t.Errorf("no local accounts without Entra: %v, want InvalidArgument", err)
	}

	if c, err := m.GetCluster(ctx, "rg-1", "c1"); err != nil || c.Location != "eastus" {
		t.Errorf("after the refused update: %+v (%v)", c, err)
	}

	groups := []string{"g1"}
	c := putAADCluster(t, m, func(in *driver.ClusterInput) {
		in.AADProfile = &driver.AADProfile{Managed: true, AdminGroupObjectIDs: groups}
	})
	groups[0] = "changed by the caller"

	wantAAD(t, "integration turned on", c, emulatorTenantID, false, "g1")

	putAADCluster(t, m, func(in *driver.ClusterInput) { in.DisableLocalAccounts = boolPtr(true) })
	wantAAD(t, "a PUT without the profile", putAADCluster(t, m, nil), emulatorTenantID, true, "g1")

	c = putAADCluster(t, m, func(in *driver.ClusterInput) {
		in.AADProfile = &driver.AADProfile{Managed: true, EnableAzureRBAC: true, TenantID: "t2", AdminGroupObjectIDs: []string{"g2", "g3"}}
	})
	wantAAD(t, "a new profile", c, "t2", true, "g2", "g3")

	creds, ok := api.Credentials(m.k8sUIDs[clusterKey("rg-1", "c1")])
	if want := (k8sdriver.SignIn{Entra: true, NoLocalAccounts: true}); !ok || creds.SignIn != want {
		t.Errorf("the data plane knows %+v, want %+v", creds.SignIn, want)
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	restored, err := dst.GetCluster(ctx, "rg-1", "c1")
	if err != nil {
		t.Fatal(err)
	}

	wantAAD(t, "restored", restored, "t2", true, "g2", "g3")
}

func TestAdminKubeconfigRefusedWithoutLocalAccounts(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	api := kubernetes.NewAPIServer()
	api.SetBaseURL("http://127.0.0.1:8080")
	m.SetK8sAPI(api)

	list := func(role driver.CredentialRole, format string) string {
		t.Helper()

		kubeconfig, err := m.ListClusterCredentials(ctx, "rg-1", "c1", role, format)
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}

		return string(kubeconfig)
	}

	if _, err := m.ListClusterCredentials(ctx, "rg-1", "c1", driver.CredentialAdmin, ""); !cerrors.IsNotFound(err) {
		t.Errorf("credentials of a missing cluster: %v, want NotFound", err)
	}

	putAADCluster(t, m, nil)

	token := api.ClusterToken(m.k8sUIDs[clusterKey("rg-1", "c1")])
	static := list(driver.CredentialAdmin, "")

	if !strings.Contains(static, token) || list(driver.CredentialUser, "exec") != static {
		t.Errorf("a cluster without Entra gives one static kubeconfig, whatever the format:\n%s", static)
	}

	putAADCluster(t, m, func(in *driver.ClusterInput) { in.AADProfile = &driver.AADProfile{Managed: true, TenantID: "tenant-1"} })

	if list(driver.CredentialAdmin, "") != static {
		t.Error("the admin kubeconfig changed with the Entra integration")
	}

	for format, signIn := range map[string]string{"": "command: kubelogin", "exec": "command: kubelogin", "azure": "name: azure"} {
		user := list(driver.CredentialUser, format)
		if strings.Contains(user, token) || !strings.Contains(user, signIn) || !strings.Contains(user, "tenant-1") ||
			!strings.Contains(user, kubernetes.AKSServerAppID) {
			t.Errorf("user kubeconfig, format %q:\n%s", format, user)
		}
	}

	putAADCluster(t, m, func(in *driver.ClusterInput) { in.DisableLocalAccounts = boolPtr(true) })

	for _, role := range []driver.CredentialRole{driver.CredentialAdmin, driver.CredentialMonitoringUser} {
		_, err := m.ListClusterCredentials(ctx, "rg-1", "c1", role, "")
		if !cerrors.IsFailedPrecondition(err) || cerrors.ReasonOf(err) != driver.ReasonLocalAccountsDisabled {
			t.Errorf("%s without local accounts: %v", role, err)
		}
	}

	if user := list(driver.CredentialUser, ""); !strings.Contains(user, "command: kubelogin") {
		t.Errorf("user kubeconfig without local accounts:\n%s", user)
	}
}

// TestClusterResultIsACopy: a caller that changes a returned cluster, or the
// input it sent, does not change the stored one.
func TestClusterResultIsACopy(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	created := putAADCluster(t, m, func(in *driver.ClusterInput) {
		in.AADProfile = &driver.AADProfile{Managed: true, TenantID: "t1", AdminGroupObjectIDs: []string{"g1"}}
	})

	listed, err := m.ListClusters(ctx)
	if err != nil {
		t.Fatal(err)
	}

	read, err := m.GetCluster(ctx, "rg-1", "c1")
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []*driver.ManagedCluster{created, &listed[0], read} {
		c.AADProfile.TenantID = "changed"
		c.AADProfile.AdminGroupObjectIDs[0] = "changed"
	}

	stored, err := m.GetCluster(ctx, "rg-1", "c1")
	if err != nil {
		t.Fatal(err)
	}

	wantAAD(t, "stored", stored, "t1", false, "g1")
}
