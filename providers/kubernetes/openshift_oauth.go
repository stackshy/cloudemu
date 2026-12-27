package kubernetes

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// OAuthDefaultUser is the user of an OpenShift request with no known OAuth
// token, such as one with the admin kubeconfig: the well-known bootstrap admin.
const OAuthDefaultUser = "kubeadmin"

// resourceUsers holds a user.openshift.io User per user who signed in, and
// resourceIdentities what their identity provider calls them.
const (
	resourceUsers      = "users"
	resourceIdentities = "identities"
)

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

// mintOAuthToken issues a fresh OpenShift-style bearer token for user of cluster
// uid and records the token->user mapping for whoami. A user of an identity
// provider gets a User and an Identity on the first login; kubeadmin, of no
// provider, has neither. It returns "" when uid is unknown.
func (s *APIServer) mintOAuthToken(uid, provider, user string) string {
	cs := s.Lookup(uid)
	if cs == nil {
		return ""
	}

	token := "sha256~" + newUID() + newUID()

	cs.mu.Lock()
	defer cs.mu.Unlock()

	cs.oauthTokens[token] = user

	if provider != "" {
		u := cs.addUserObjectLocked(resourceUsers, newUserObject(user, provider+":"+user))
		cs.addUserObjectLocked(resourceIdentities, newIdentityObject(provider, user, u))
	}

	return token
}

// addUserObjectLocked stores a new user.openshift.io object unless one of its
// name exists, and returns the stored one. The caller holds s.mu.
func (s *ClusterState) addUserObjectLocked(resource string, obj *unstructured.Unstructured) *unstructured.Unstructured {
	st := s.reg.getStore(apiGroupOSUser, "v1", resource)
	if st == nil {
		return obj
	}

	key := objKey("", obj.GetName())
	if stored, ok := st.items[key]; ok {
		return stored
	}

	s.stampRegistryRVLocked(obj)
	st.items[key] = obj
	st.watch.publish(EventAdded, "", *obj.DeepCopy())

	return obj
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

	return &Result{Object: newUserObject(user, "")}, nil
}

// user is the caller's username.
func (r *Request) user() string {
	if r.User == "" {
		return OAuthDefaultUser
	}

	return r.User
}

// newUserObject builds a user.openshift.io/v1 User with the default groups a
// real cluster reports for an authenticated OAuth identity. identity is empty
// for a user no identity provider knows.
func newUserObject(name, identity string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiGroupOSUser + "/v1",
		"kind":       "User",
		"metadata": map[string]any{
			"name":              name,
			"creationTimestamp": nil,
		},
		"fullName":  name,
		fieldGroups: oauthGroups(),
	}}
	if identity != "" {
		u.Object[resourceIdentities] = []any{identity}
	}

	u.SetUID(types.UID(newUID()))
	u.SetResourceVersion("1")

	return u
}

// newIdentityObject builds the Identity of a user the identity provider knows.
func newIdentityObject(provider, name string, user *unstructured.Unstructured) *unstructured.Unstructured {
	id := newClusterScoped(apiGroupOSUser, kindIdentity, provider+":"+name)
	id.Object["providerName"] = provider
	id.Object["providerUserName"] = name
	_ = unstructured.SetNestedField(id.Object, user.GetName(), "user", keyName)
	_ = unstructured.SetNestedField(id.Object, string(user.GetUID()), "user", "uid")

	return id
}
