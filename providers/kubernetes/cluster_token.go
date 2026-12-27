package kubernetes

import "crypto/subtle"

// clusterTokenPrefix starts every bearer token a cluster issues in its
// kubeconfigs, so a token in a log reads as an emulator token.
//
//nolint:gosec // G101: a token prefix, not a credential.
const clusterTokenPrefix = "cloudemu-k8s-"

// newClusterToken mints the bearer token a new cluster's kubeconfigs carry.
func newClusterToken() string {
	return clusterTokenPrefix + newUID() + newUID()
}

// ClusterCredentials is what the authenticate stage knows about a cluster: the
// managed control plane that created it, the cluster's name there, the
// Kubernetes minor version it runs and the API surface it serves.
type ClusterCredentials struct {
	Distribution Distribution
	Name         string
	Minor        int
	Flavor       Flavor
}

// SetClusterOwner records the managed control plane that created cluster uid
// and the cluster's name there. The authenticate stage uses it to pick how a
// bearer token is verified and what an anonymous request gets. It reports
// false when uid is unknown.
func (s *APIServer) SetClusterOwner(uid string, d Distribution, name string) bool {
	state := s.Lookup(uid)
	if state == nil {
		return false
	}

	state.mu.Lock()
	state.distribution = d
	state.name = name
	state.mu.Unlock()

	return true
}

// ClusterToken returns the bearer token the kubeconfigs of cluster uid carry,
// or "" when uid is unknown.
func (s *APIServer) ClusterToken(uid string) string {
	state := s.Lookup(uid)
	if state == nil {
		return ""
	}

	state.mu.RLock()
	defer state.mu.RUnlock()

	return state.token
}

// Credentials returns what the authenticate stage needs to know about cluster
// uid, or false when uid is unknown.
func (s *APIServer) Credentials(uid string) (ClusterCredentials, bool) {
	state := s.Lookup(uid)
	if state == nil {
		return ClusterCredentials{}, false
	}

	state.mu.RLock()
	defer state.mu.RUnlock()

	return ClusterCredentials{
		Distribution: state.distribution, Name: state.name, Flavor: state.flavor, Minor: minorOf(state.serverVersionLocked()),
	}, true
}

// VerifyToken reports whether cluster uid issued token: the token of its
// kubeconfigs, or one its OpenShift OAuth server minted.
//
//cloudemu:nointercept the auth stage's check, not a caller's request
func (s *APIServer) VerifyToken(uid, token string) bool {
	state := s.Lookup(uid)
	if state == nil || token == "" {
		return false
	}

	state.mu.RLock()
	defer state.mu.RUnlock()

	if subtle.ConstantTimeCompare([]byte(token), []byte(state.token)) == 1 {
		return true
	}

	_, ok := state.oauthTokens[token]

	return ok
}
