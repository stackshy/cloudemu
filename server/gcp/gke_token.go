package gcp

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// gkeTokenVerifier is the GCP adapter of the Kubernetes authenticate stage: a
// GKE cluster takes the Google OAuth access tokens this server issues, the
// ones gke-gcloud-auth-plugin hands kubectl.
func gkeTokenVerifier(auth *oauth.Authenticator) kubeserver.Verifier {
	return func(r *http.Request, _ k8sdriver.ClusterCredentials, token string) bool {
		_, ok := auth.Authenticate(r.Context(), r.Host, token)

		return ok
	}
}
