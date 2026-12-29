package kubernetes

import "fmt"

// RenderKubeconfig returns a syntactically-valid kubeconfig YAML pointing at
// apiServerBase + /k8s/<uid>. Callers (AKS ListClusterAdminCredentials and
// the AKS Mock's Kubeconfig method in particular) hand this to clients as the
// cluster's credentials.
//
// apiServerBase is the URL of the SDK-compat httptest server (e.g. the value
// of httptest.Server.URL); cluster's data-plane URL appends /k8s/<uid> to
// that base. clusterName is what the kubeconfig surfaces in its clusters[],
// users[], and contexts[] entries, typically the cloud's own cluster name.
// token is the cluster's bearer token (APIServer.ClusterToken), which the
// data plane requires under --enforce-auth.
//
// caData is the CA the data plane is served with (config.Options.ClusterCAData).
// Over a plain-HTTP base URL client-go ignores it; over the HTTPS `serve`
// endpoint it validates the handshake, no skip-verify.
func RenderKubeconfig(apiServerBase, uid, clusterName, token, caData string) []byte {
	return renderKubeconfig(apiServerBase, uid, clusterName, caData, "    token: "+token)
}

const (
	// AKSServerAppID is the application id of the AKS Microsoft Entra server, the
	// audience of the tokens a cluster takes. It is the same in every tenant.
	// https://azure.github.io/kubelogin/concepts/aks.html
	AKSServerAppID = "6dae42f8-4368-4678-94ff-3960e28e3630"

	// kubeloginClientID is the public client kubelogin signs users in with.
	kubeloginClientID = "80faf920-1908-4b52-b5ef-a8e7bedfc67a"
)

// RenderEntraKubeconfig returns the user kubeconfig of an AKS cluster with
// Microsoft Entra integration. It holds no credential: kubectl runs kubelogin
// for a token of tenant, or uses its old azure auth provider when authProvider
// is set.
// https://learn.microsoft.com/en-us/rest/api/aks/managed-clusters/list-cluster-user-credentials
func RenderEntraKubeconfig(apiServerBase, uid, clusterName, caData, tenant string, authProvider bool) []byte {
	user := fmt.Sprintf(`    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      args:
      - get-token
      - --environment
      - AzurePublicCloud
      - --server-id
      - %s
      - --client-id
      - %s
      - --tenant-id
      - %s
      - --login
      - devicecode
      command: kubelogin
      env: null
      provideClusterInfo: false`, AKSServerAppID, kubeloginClientID, tenant)

	if authProvider {
		user = fmt.Sprintf(`    auth-provider:
      config:
        apiserver-id: %s
        client-id: %s
        config-mode: "1"
        environment: AzurePublicCloud
        tenant-id: %s
      name: azure`, AKSServerAppID, kubeloginClientID, tenant)
	}

	return renderKubeconfig(apiServerBase, uid, clusterName, caData, user)
}

// renderKubeconfig renders the kubeconfig of one cluster with the indented YAML
// of its user.
func renderKubeconfig(apiServerBase, uid, clusterName, caData, user string) []byte {
	server := apiServerBase + PathPrefix + uid

	return fmt.Appendf(nil, `apiVersion: v1
kind: Config
clusters:
- name: %s
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: %s
  user:
%s
contexts:
- name: %s
  context:
    cluster: %s
    user: %s
    namespace: default
current-context: %s
`, clusterName, server, caData, clusterName, user, clusterName, clusterName, clusterName, clusterName)
}
