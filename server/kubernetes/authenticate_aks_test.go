package kubernetes_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	azuread "github.com/stackshy/cloudemu/v2/providers/azure/aad"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// TestAKSSignIn: Entra tokens open only a cluster with the integration, and the
// kubeconfig token only one with local accounts.
func TestAKSSignIn(t *testing.T) {
	api := k8s.NewAPIServer()
	tokens := azuread.NewIssuer(api.Clock())
	issue := func(audience string) string {
		return tokens.IssueToken(iamdriver.AzureTokenGrant{Tenant: "t", Audience: audience}).Token
	}
	entraToken := issue(k8s.AKSServerAppID)

	verifiers := &kubeserver.Verifiers{}
	verifiers.RegisterAKS(tokens)

	for name, c := range map[string]struct {
		signIn        k8sdriver.SignIn
		verifiers     *kubeserver.Verifiers
		entra, static bool
	}{
		"local accounts only":  {k8sdriver.SignIn{}, verifiers, false, true},
		"Entra and local":      {k8sdriver.SignIn{Entra: true}, verifiers, true, true},
		"Entra only":           {k8sdriver.SignIn{Entra: true, NoLocalAccounts: true}, verifiers, true, false},
		"Entra, no Azure here": {k8sdriver.SignIn{Entra: true}, nil, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			base := gated(t, api, c.verifiers)
			uid, _ := api.RegisterCluster()
			require.True(t, api.SetClusterOwner(uid, k8sdriver.DistributionAKS, name))
			require.True(t, api.SetClusterSignIn(uid, c.signIn))

			for token, accepted := range map[string]bool{entraToken: c.entra, api.ClusterToken(uid): c.static, adminToken: true,
				issue("https://management.azure.com"): false} {
				err := listNamespaces(t.Context(), clientset(t, base, uid, token))
				if accepted {
					assert.NoError(t, err)
				} else {
					assert.True(t, apierrors.IsUnauthorized(err), "%v", err)
				}
			}
		})
	}

	assert.False(t, api.SetClusterSignIn("gone", k8sdriver.SignIn{}))
}
