package aks_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const aadTenant = "44444444-4444-4444-4444-444444444444"

// TestSDKAADCluster drives a cluster with Microsoft Entra integration: the
// profile reads back, the user kubeconfig runs kubelogin, and without local
// accounts there is no admin kubeconfig.
func TestSDKAADCluster(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	api := kubernetes.NewAPIServer()
	p.AKS.SetK8sAPI(api)

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{AKS: p.AKS, K8sAPI: api}))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	ensureRG(t, ts, "sub-1", "rg-1")

	clusters := newAKSClusterClient(t, ts)

	put := func(noLocalAccounts bool) (armcontainerservice.ManagedCluster, error) {
		poller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "aad", armcontainerservice.ManagedCluster{
			Location: to.Ptr("eastus"),
			Properties: &armcontainerservice.ManagedClusterProperties{
				DNSPrefix: to.Ptr("aad"), DisableLocalAccounts: to.Ptr(noLocalAccounts),
				AADProfile: &armcontainerservice.ManagedClusterAADProfile{
					Managed: to.Ptr(true), TenantID: to.Ptr(aadTenant), AdminGroupObjectIDs: []*string{to.Ptr("group-1")},
				},
			},
		}, nil)
		if err != nil {
			return armcontainerservice.ManagedCluster{}, err
		}

		res, err := poller.PollUntilDone(ctx, nil)

		return res.ManagedCluster, err
	}

	_, err := put(false)
	require.NoError(t, err)

	got, err := clusters.Get(ctx, "rg-1", "aad", nil)
	require.NoError(t, err)
	require.NotNil(t, got.Properties.AADProfile)
	assert.True(t, *got.Properties.AADProfile.Managed)
	assert.False(t, *got.Properties.AADProfile.EnableAzureRBAC)
	assert.Equal(t, aadTenant, *got.Properties.AADProfile.TenantID)
	assert.Equal(t, "group-1", *got.Properties.AADProfile.AdminGroupObjectIDs[0])
	assert.False(t, *got.Properties.DisableLocalAccounts)

	user := func(format armcontainerservice.Format) *clientcmdapi.AuthInfo {
		t.Helper()

		res, err := clusters.ListClusterUserCredentials(ctx, "rg-1", "aad",
			&armcontainerservice.ManagedClustersClientListClusterUserCredentialsOptions{Format: to.Ptr(format)})
		require.NoError(t, err)

		return authInfo(t, res.CredentialResults, "clusterUser")
	}

	exec := user(armcontainerservice.FormatExec)
	require.NotNil(t, exec.Exec)
	assert.Equal(t, "kubelogin", exec.Exec.Command)
	assert.Subset(t, exec.Exec.Args, []string{"get-token", "--server-id", kubernetes.AKSServerAppID, "--tenant-id", aadTenant})

	old := user(armcontainerservice.FormatAzure)
	require.NotNil(t, old.AuthProvider)
	assert.Equal(t, "azure", old.AuthProvider.Name)
	assert.Equal(t, aadTenant, old.AuthProvider.Config["tenant-id"])

	admin, err := clusters.ListClusterAdminCredentials(ctx, "rg-1", "aad", nil)
	require.NoError(t, err)
	assert.NotEmpty(t, authInfo(t, admin.CredentialResults, "clusterAdmin").Token)

	updated, err := put(true)
	require.NoError(t, err)
	assert.True(t, *updated.Properties.DisableLocalAccounts)

	_, err = clusters.ListClusterAdminCredentials(ctx, "rg-1", "aad", nil)

	var re *azcore.ResponseError
	require.ErrorAs(t, err, &re)
	assert.Equal(t, http.StatusBadRequest, re.StatusCode)
	assert.Equal(t, "BadRequest", re.ErrorCode)
	assert.ErrorContains(t, err, "set to disable local accounts")
}

// authInfo returns the user of the one kubeconfig in res, whose name is name.
func authInfo(t *testing.T, res armcontainerservice.CredentialResults, name string) *clientcmdapi.AuthInfo {
	t.Helper()
	require.Len(t, res.Kubeconfigs, 1)
	assert.Equal(t, name, *res.Kubeconfigs[0].Name)

	cfg, err := clientcmd.Load(res.Kubeconfigs[0].Value)
	require.NoError(t, err)
	require.Len(t, cfg.AuthInfos, 1)

	return cfg.AuthInfos[cfg.Contexts[cfg.CurrentContext].AuthInfo]
}
