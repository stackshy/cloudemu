package kubernetes

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// OAuthDefaultUser is the user of an OpenShift request with no known OAuth
// token (the well-known bootstrap admin). The emulator authenticates no one,
// so an unrecognized token still resolves to a usable identity.
const OAuthDefaultUser = "kubeadmin"

// resourceUsers holds a user.openshift.io User per user who signed in.
const resourceUsers = "users"

// fieldGroups names a user's groups in a User and in the reviews.
const fieldGroups = "groups"

// groupAuthenticated is the group of every signed-in user.
const groupAuthenticated = "system:authenticated"

// oauthGroups are the groups of a user who signed in through the OAuth server.
func oauthGroups() []any {
	return []any{groupAuthenticated, groupAuthenticated + ":oauth"}
}

// OAuthTokenUser returns the user an OpenShift cluster's OAuth server minted
// token for, or "" when the cluster did not mint it.
func (s *APIServer) OAuthTokenUser(uid, token string) string {
	cs := s.Lookup(uid)
	if cs == nil {
		return ""
	}

	cs.mu.RLock()
	defer cs.mu.RUnlock()

	return cs.oauthTokens[token]
}

// MintOAuthToken issues a fresh OpenShift-style bearer token for user of
// cluster uid, records the token->user mapping for whoami, and upserts the
// User object so a subsequent `oc get user` sees it. It returns "" when uid is
// unknown.
func (s *APIServer) MintOAuthToken(uid, user string) string {
	cs := s.Lookup(uid)
	if cs == nil {
		return ""
	}

	token := "sha256~" + newUID() + newUID()

	cs.mu.Lock()
	defer cs.mu.Unlock()

	cs.oauthTokens[token] = user

	if st := cs.reg.getStore(apiGroupOSUser, "v1", resourceUsers); st != nil {
		key := objKey("", user)
		if _, exists := st.items[key]; !exists {
			u := newUserObject(user)
			cs.stampRegistryRVLocked(u)
			st.items[key] = u
			st.watch.publish(EventAdded, "", *u.DeepCopy())
		}
	}

	return token
}

// whoamiName is the name under which users/~ is the caller.
const whoamiName = "~"

// whoami answers a get of users/~, the self-user lookup `oc whoami` and
// `oc login` use to confirm the identity.
func (s *ClusterState) whoami(req *Request) (*Result, error) {
	user := req.user()

	s.mu.RLock()
	defer s.mu.RUnlock()

	if st := s.reg.getStore(apiGroupOSUser, "v1", resourceUsers); st != nil {
		if stored := st.items[objKey("", user)]; stored != nil {
			return &Result{Object: stored.DeepCopy()}, nil
		}
	}

	return &Result{Object: newUserObject(user)}, nil
}

// user is the caller's username.
func (r *Request) user() string {
	if r.User == "" {
		return OAuthDefaultUser
	}

	return r.User
}

// newUserObject builds a user.openshift.io/v1 User with the default groups a
// real cluster reports for an authenticated OAuth identity.
func newUserObject(name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiGroupOSUser + "/v1",
		"kind":       "User",
		"metadata": map[string]any{
			"name":              name,
			"creationTimestamp": nil,
		},
		"fullName":   name,
		"identities": []any{"cloudemu:" + name},
		fieldGroups:  oauthGroups(),
	}}
	u.SetUID(types.UID(newUID()))
	u.SetResourceVersion("1")

	return u
}
