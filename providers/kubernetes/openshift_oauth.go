package kubernetes

import (
	"slices"
	"strconv"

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

// mintOAuthToken issues a fresh OpenShift-style bearer token for user of the
// identity provider idp in cluster uid and records the token->user mapping for
// whoami. A user of an identity provider gets a User and an Identity on the
// first login; kubeadmin, of no provider, has neither. ok is false when the
// identity maps to no User, and when uid is unknown.
func (s *APIServer) mintOAuthToken(uid string, idp loginProvider, user string) (token string, ok bool) {
	cs := s.Lookup(uid)
	if cs == nil {
		return "", false
	}

	cs.mu.Lock()
	defer cs.mu.Unlock()

	if idp.name != "" {
		if user = cs.userOfIdentityLocked(idp, user); user == "" {
			return "", false
		}
	}

	token = "sha256~" + newUID() + newUID()
	cs.oauthTokens[token] = user

	return token, true
}

// userOfIdentityLocked returns the name of the User that login at idp maps to,
// or "" when OpenShift refuses the login. A first login makes the Identity, and
// from then on the Identity and its User must both exist and name each other.
// The caller holds s.mu.
func (s *ClusterState) userOfIdentityLocked(idp loginProvider, login string) string {
	users := s.reg.getStore(apiGroupOSUser, "v1", resourceUsers)
	identities := s.reg.getStore(apiGroupOSUser, "v1", resourceIdentities)

	if users == nil || identities == nil {
		return login
	}

	identity := idp.name + ":" + login

	if id, ok := identities.items[objKey("", identity)]; ok {
		name, _, _ := unstructured.NestedString(id.Object, "user", keyName)
		uid, _, _ := unstructured.NestedString(id.Object, "user", "uid")

		if u := users.items[objKey("", name)]; u != nil && string(u.GetUID()) == uid && hasIdentity(u, identity) {
			return name
		}

		return ""
	}

	u := s.provisionUserLocked(users, idp.mappingMethod, login, identity)
	if u == nil {
		return ""
	}

	s.putUserObjectLocked(identities, newIdentityObject(idp.name, login, u))

	return u.GetName()
}

// The mapping methods of an identity provider: what a first login does when a
// User of the same name exists.
// See "Understanding identity provider configuration" in the OpenShift docs.
const (
	mappingClaim    = "claim"    // refuse it
	mappingLookup   = "lookup"   // always refuse it: an admin makes the User and the Identity
	mappingGenerate = "generate" // make a User of another name
	mappingAdd      = "add"      // map the identity to it too
)

// provisionUserLocked returns the User a new identity maps to, or nil when the
// mapping method allows none. The caller holds s.mu.
func (s *ClusterState) provisionUserLocked(users *registryStore, method, login, identity string) *unstructured.Unstructured {
	if method == mappingLookup {
		return nil
	}

	name := login

	for n := 2; ; n++ {
		u := users.items[objKey("", name)]

		switch {
		case u == nil:
			return s.putUserObjectLocked(users, newUserObject(name, identity))
		case hasIdentity(u, identity):
			return u
		case method == mappingAdd:
			ids, _, _ := unstructured.NestedStringSlice(u.Object, resourceIdentities)
			u = u.DeepCopy()
			_ = unstructured.SetNestedStringSlice(u.Object, append(ids, identity), resourceIdentities)

			return s.putUserObjectLocked(users, u)
		case method != mappingGenerate:
			return nil
		}

		name = login + strconv.Itoa(n)
	}
}

func hasIdentity(user *unstructured.Unstructured, identity string) bool {
	ids, _, _ := unstructured.NestedStringSlice(user.Object, resourceIdentities)

	return slices.Contains(ids, identity)
}

// putUserObjectLocked stores a new or changed user.openshift.io object and
// returns it. The caller holds s.mu.
func (s *ClusterState) putUserObjectLocked(st *registryStore, obj *unstructured.Unstructured) *unstructured.Unstructured {
	key, event := objKey("", obj.GetName()), EventAdded
	if _, ok := st.items[key]; ok {
		event = EventModified
	}

	s.stampRegistryRVLocked(obj)
	st.items[key] = obj
	st.watch.publish(event, "", *obj.DeepCopy())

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
