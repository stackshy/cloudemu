package kubernetes

import (
	"bufio"
	"bytes"
	"cmp"
	"slices"
	"strings"

	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8sdriver "github.com/stackshy/cloudemu/v2/services/kubernetescluster/driver"
)

// The users an OpenShift cluster knows, as on a real one: the hash of the
// kubeadmin password is in the Secret kubeadmin in kube-system, and the OAuth
// object cluster names the identity providers, whose htpasswd files are Secrets
// in openshift-config. A user who edits these objects changes who may log in.
// https://docs.redhat.com/en/documentation/openshift_container_platform/4.17/html/authentication_and_authorization/
const (
	kubeadminUser          = OAuthDefaultUser
	kubeadminNamespace     = "kube-system"
	openShiftConfigNS      = "openshift-config"
	resourceOAuths         = "oauths"
	oauthClusterName       = "cluster"
	providerTypeHTPasswd   = "HTPasswd"
	htpasswdKey            = "htpasswd"
	fieldIdentityProviders = "identityProviders"
	fieldMappingMethod     = "mappingMethod"
	keyName                = "name"
	kindOAuth              = "OAuth"
	kindIdentity           = "Identity"
)

// HashPassword returns the bcrypt hash an htpasswd file holds for password.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", cerrors.New(cerrors.InvalidArgument, "the password is longer than 72 bytes")
	}

	return string(hash), nil
}

// SetKubeadminPassword gives cluster uid the user kubeadmin with password. An
// unknown cluster, or a password longer than 72 bytes, is a no-op.
func (s *APIServer) SetKubeadminPassword(uid, password string) {
	cs := s.openShift(uid)
	hash, err := HashPassword(password)

	if cs == nil || err != nil {
		return
	}

	cs.mu.Lock()
	defer cs.mu.Unlock()

	cs.putSecretDataLocked(kubeadminNamespace, kubeadminUser, kubeadminUser, []byte(hash))
}

// PutHTPasswdProvider adds the htpasswd identity provider name to cluster uid,
// with the users of hashes, a map from a name to a bcrypt hash. mappingMethod says
// how they map to Users; "" means claim. A provider that exists gets these users
// instead of its own.
func (s *APIServer) PutHTPasswdProvider(uid, name, mappingMethod string, hashes map[string]string) {
	cs := s.openShift(uid)
	if cs == nil {
		return
	}

	cs.mu.Lock()
	defer cs.mu.Unlock()

	secret := htpasswdSecret(name)
	cs.putSecretDataLocked(openShiftConfigNS, secret, htpasswdKey, htpasswdFile(hashes))
	cs.editProvidersLocked(func(providers []any) []any {
		return append(withoutProvider(providers, name), map[string]any{
			keyName: name, fieldMappingMethod: cmp.Or(mappingMethod, mappingClaim), fieldType: providerTypeHTPasswd,
			htpasswdKey: map[string]any{"fileData": map[string]any{keyName: secret}},
		})
	})
}

// DeleteIdentityProvider removes the identity provider name and its users from
// cluster uid. The User objects of those who logged in stay, as on a real cluster.
func (s *APIServer) DeleteIdentityProvider(uid, name string) {
	cs := s.openShift(uid)
	if cs == nil {
		return
	}

	cs.mu.Lock()
	defer cs.mu.Unlock()

	cs.editProvidersLocked(func(providers []any) []any { return withoutProvider(providers, name) })

	key := secretKey(openShiftConfigNS, htpasswdSecret(name))
	if sec, ok := cs.secrets[key]; ok {
		delete(cs.secrets, key)
		cs.wSecrets.publish(EventDeleted, openShiftConfigNS, *sec.DeepCopy())
	}
}

// Login checks a name and a password against the users of cluster uid. When they
// are right and the identity maps to a User it returns a new token of that User;
// else, and for an unknown cluster, ok is false.
func (s *APIServer) Login(uid, user, password string) (token string, ok bool) {
	cs := s.openShift(uid)
	if cs == nil {
		return "", false
	}

	// The comparison is slow on purpose, so it runs without the lock.
	for _, h := range cs.loginHashes(user) {
		if bcrypt.CompareHashAndPassword(h.hash, []byte(password)) != nil {
			continue
		}

		if token, ok = s.mintOAuthToken(uid, h.provider, user); ok {
			return token, true
		}
	}

	return "", false
}

// openShift returns the state of cluster uid, or nil when it is unknown or no
// OpenShift cluster.
func (s *APIServer) openShift(uid string) *ClusterState {
	if cs := s.Lookup(uid); cs != nil && cs.flavor == k8sdriver.FlavorOpenShift {
		return cs
	}

	return nil
}

// loginProvider is an identity provider at a login. kubeadmin belongs to none,
// the zero value.
type loginProvider struct {
	name          string
	mappingMethod string
}

// loginHash is a hash a password may match, and the identity provider it is of.
type loginHash struct {
	provider loginProvider
	hash     []byte
}

func (s *ClusterState) loginHashes(user string) []loginHash {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if user == kubeadminUser {
		if sec, ok := s.secrets[secretKey(kubeadminNamespace, kubeadminUser)]; ok {
			return []loginHash{{hash: slices.Clone(sec.Data[kubeadminUser])}}
		}

		return nil
	}

	var out []loginHash

	for _, p := range s.providersLocked() {
		idp, _ := p.(map[string]any)
		if idp[fieldType] != providerTypeHTPasswd {
			continue
		}

		secret, _, _ := unstructured.NestedString(idp, htpasswdKey, "fileData", keyName)
		if sec, ok := s.secrets[secretKey(openShiftConfigNS, secret)]; ok {
			if hash := hashOf(sec.Data[htpasswdKey], user); hash != nil {
				name, _ := idp[keyName].(string)
				method, _ := idp[fieldMappingMethod].(string)
				out = append(out, loginHash{provider: loginProvider{name, cmp.Or(method, mappingClaim)}, hash: hash})
			}
		}
	}

	return out
}

// hashOf returns the hash of user in an htpasswd file, or nil.
func hashOf(file []byte, user string) []byte {
	lines := bufio.NewScanner(bytes.NewReader(file))
	for lines.Scan() {
		if name, hash, ok := strings.Cut(strings.TrimSpace(lines.Text()), ":"); ok && name == user {
			return []byte(hash)
		}
	}

	return nil
}

func htpasswdFile(hashes map[string]string) []byte {
	lines := make([]string, 0, len(hashes))
	for user, hash := range hashes {
		lines = append(lines, user+":"+hash+"\n")
	}

	slices.Sort(lines)

	return []byte(strings.Join(lines, ""))
}

// htpasswdSecret names the Secret of the htpasswd provider name.
func htpasswdSecret(name string) string { return "htpasswd-" + name }

func withoutProvider(providers []any, name string) []any {
	return slices.DeleteFunc(slices.Clone(providers), func(p any) bool {
		idp, _ := p.(map[string]any)

		return idp[keyName] == name
	})
}

// providersLocked returns the identity providers of the OAuth object. The
// caller holds s.mu.
func (s *ClusterState) providersLocked() []any {
	st := s.reg.getStore(apiGroupOSConfig, "v1", resourceOAuths)
	if st == nil {
		return nil
	}

	oauth, ok := st.items[objKey("", oauthClusterName)]
	if !ok {
		return nil
	}

	providers, _, _ := unstructured.NestedSlice(oauth.Object, "spec", fieldIdentityProviders)

	return providers
}

// editProvidersLocked replaces the identity providers with what edit returns.
// The caller holds s.mu.
func (s *ClusterState) editProvidersLocked(edit func([]any) []any) {
	st := s.reg.getStore(apiGroupOSConfig, "v1", resourceOAuths)
	if st == nil {
		return
	}

	key, event := objKey("", oauthClusterName), EventModified

	oauth, ok := st.items[key]
	if !ok {
		oauth, event = newOAuthObject(), EventAdded
	}

	oauth = oauth.DeepCopy()
	_ = unstructured.SetNestedSlice(oauth.Object, edit(s.providersLocked()), "spec", fieldIdentityProviders)

	s.stampRegistryRVLocked(oauth)
	st.items[key] = oauth
	st.watch.publish(event, "", *oauth.DeepCopy())
}

// putSecretDataLocked creates or updates an Opaque Secret with one key. The
// caller holds s.mu.
func (s *ClusterState) putSecretDataLocked(namespace, name, key string, value []byte) {
	event := EventAdded
	sec := &corev1.Secret{
		TypeMeta:   metav1.TypeMeta{Kind: kindSecret, APIVersion: apiVersionV1},
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Type:       corev1.SecretTypeOpaque,
	}

	if old, ok := s.secrets[secretKey(namespace, name)]; ok {
		sec, event = old.DeepCopy(), EventModified
	} else {
		sec.UID, sec.CreationTimestamp = types.UID(newUID()), s.now()
	}

	sec.Data = map[string][]byte{key: value}
	sec.ResourceVersion = s.nextClusterRVLocked()
	s.secrets[secretKey(namespace, name)] = sec
	s.wSecrets.publish(event, namespace, *sec.DeepCopy())
}
