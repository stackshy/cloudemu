package kubernetes

import (
	"net/http"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// RegisterAKS sets the Azure adapter: an AKS cluster with Microsoft Entra
// integration takes the access tokens kubelogin gets for the AKS server
// application from tokens.
func (v *Verifiers) RegisterAKS(tokens iamdriver.AzureTokens) {
	v.Register(k8sdriver.DistributionAKS, func(_ *http.Request, _ k8sdriver.ClusterCredentials, token string) bool {
		_, err := tokens.VerifyTokenFor(token, k8s.AKSServerAppID)

		return err == nil
	})
}
