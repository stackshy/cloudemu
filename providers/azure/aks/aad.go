package aks

import (
	"cmp"
	"context"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

// resolveSignIn sets how users sign in to the cluster: the Microsoft Entra
// integration, which stays once it is on, and whether local accounts exist.
// Only a cluster with the integration can do without them, see
// https://learn.microsoft.com/en-us/azure/aks/manage-local-accounts-managed-azure-ad.
func resolveSignIn(cluster *driver.ManagedCluster, input *driver.ClusterInput) error {
	if in := input.AADProfile; in != nil {
		p := *in
		p.AdminGroupObjectIDs = slices.Clone(in.AdminGroupObjectIDs)
		p.TenantID = cmp.Or(in.TenantID, emulatorTenantID)
		cluster.AADProfile = &p
	}

	if input.DisableLocalAccounts != nil {
		cluster.DisableLocalAccounts = *input.DisableLocalAccounts
	}

	if cluster.DisableLocalAccounts && cluster.AADProfile == nil {
		return cerrors.New(cerrors.InvalidArgument,
			"disableLocalAccounts must only be used on managed clusters that are Microsoft Entra ID enabled.")
	}

	return nil
}

// ListClusterCredentials returns the kubeconfig of role for a cluster. format
// picks how the user kubeconfig of a cluster with Microsoft Entra integration
// signs in: with kubelogin, or for CredentialFormatAzure with the old auth
// provider. It means nothing for other clusters. The other two roles have a
// static credential, which a cluster without local accounts does not hand out.
func (m *Mock) ListClusterCredentials(
	ctx context.Context, rg, name string, role driver.CredentialRole, format string,
) ([]byte, error) {
	cluster, err := m.GetCluster(ctx, rg, name)
	if err != nil {
		return nil, err
	}

	if role == driver.CredentialUser && cluster.AADProfile != nil {
		if kubeconfig := m.entraKubeconfig(cluster, format); kubeconfig != nil {
			return kubeconfig, nil
		}
	} else if cluster.DisableLocalAccounts {
		return nil, cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonLocalAccountsDisabled,
			"Getting static credential is not allowed because this cluster is set to disable local accounts.")
	}

	return m.Kubeconfig(rg, name), nil
}

// entraKubeconfig returns the kubeconfig that signs in with Microsoft Entra, or
// nil without a data plane.
func (m *Mock) entraKubeconfig(cluster *driver.ManagedCluster, format string) []byte {
	m.mu.RLock()
	defer m.mu.RUnlock()

	base, uid := m.dataPlaneLocked(cluster.ResourceGroup, cluster.Name)
	if base == "" {
		return nil
	}

	return kubernetes.RenderEntraKubeconfig(base, uid, cluster.Name, m.opts.ClusterCAData(), cluster.AADProfile.TenantID,
		format == driver.CredentialFormatAzure)
}

// dataPlaneLocked returns where the cluster is served, "" without a data plane.
// Caller must hold m.mu.
func (m *Mock) dataPlaneLocked(rg, name string) (base, uid string) {
	if m.k8sAPI == nil {
		return "", ""
	}

	uid, ok := m.k8sUIDs[clusterKey(rg, name)]
	if !ok {
		return "", ""
	}

	return m.k8sAPI.BaseURL(), uid
}
