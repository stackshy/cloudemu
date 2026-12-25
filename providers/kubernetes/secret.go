package kubernetes

import (
	"net/http"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// serveSecrets dispatches /api/v1/{namespaces/{ns}/secrets|secrets} requests.
//
// Per-resource files share the dispatch shape on purpose; each resource keeps
// its quirks (Service ClusterIP, Secret StringData merge) close to its type.
//
//nolint:dupl // see comment above.
func (s *ClusterState) serveSecrets(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != "" || route.APIVersion != apiVersionV1 {
		k8sstatus.WriteNotFound(w, "k8s api: secrets are only served at /api/v1")

		return
	}

	if route.Namespace == "" {
		if r.Method != http.MethodGet {
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: secrets cluster-wide: method not allowed: "+r.Method)

			return
		}

		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchSecrets(w, r, "")

			return
		}

		s.listSecretsAllNamespaces(w, r)

		return
	}

	if !s.namespaceExists(route.Namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		s.serveSecretCollection(w, r, route.Namespace)

		return
	}

	s.serveSecretItem(w, r, route.Namespace, route.Name)
}

func (s *ClusterState) serveSecretCollection(w http.ResponseWriter, r *http.Request, namespace string) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchSecrets(w, r, namespace)

			return
		}

		s.listSecrets(w, r, namespace)
	case http.MethodPost:
		s.createSecret(w, r, namespace)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: secrets collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) watchSecrets(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wSecrets, namespace, "v1", "Secret",
		func() []corev1.Secret { return s.collectSecretsLocked(namespace) })
}

func (s *ClusterState) serveSecretItem(w http.ResponseWriter, r *http.Request, namespace, name string) {
	switch r.Method {
	case http.MethodGet:
		s.getSecret(w, r, namespace, name)
	case http.MethodPut:
		s.updateSecret(w, r, namespace, name)
	case http.MethodPatch:
		s.patchSecret(w, r, namespace, name)
	case http.MethodDelete:
		s.deleteSecret(w, r, namespace, name)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: secret item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) createSecret(w http.ResponseWriter, r *http.Request, namespace string) {
	var in corev1.Secret
	if !readJSON(w, r, &in) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.createSecretLocked(w, r, namespace, &in)
}

// createSecretLocked persists a new Secret. The caller holds s.mu. Shared by the
// POST create path and server-side apply-create.
func (s *ClusterState) createSecretLocked(w http.ResponseWriter, r *http.Request, namespace string, in *corev1.Secret) {
	if in.Name == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: secret: metadata.name is required")

		return
	}

	if rejectURLMismatch(w, "", in.Namespace, "", namespace) {
		return
	}

	in.Namespace = namespace

	mergeStringData(in)

	key := secretKey(namespace, in.Name)

	if _, ok := s.secrets[key]; ok {
		k8sstatus.WriteAlreadyExists(w, "k8s api: secret already exists: "+key)

		return
	}

	s.stamp(&in.ObjectMeta, r)
	in.TypeMeta = metav1.TypeMeta{Kind: "Secret", APIVersion: "v1"}

	if in.Type == "" {
		in.Type = corev1.SecretTypeOpaque
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusCreated, in)

		return
	}

	sec := *in
	s.secrets[key] = &sec
	s.wSecrets.publish(EventAdded, namespace, *sec.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusCreated, &sec)
}

func (s *ClusterState) listSecrets(w http.ResponseWriter, r *http.Request, namespace string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectSecretsLocked(namespace), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.SecretList{
		TypeMeta: metav1.TypeMeta{Kind: "SecretList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) listSecretsAllNamespaces(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectSecretsLocked(""), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.SecretList{
		TypeMeta: metav1.TypeMeta{Kind: "SecretList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) collectSecretsLocked(namespace string) []corev1.Secret {
	keys := make([]string, 0, len(s.secrets))

	for k := range s.secrets {
		if namespace == "" || strings.HasPrefix(k, namespace+"/") {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	items := make([]corev1.Secret, 0, len(keys))
	for _, k := range keys {
		items = append(items, *s.secrets[k].DeepCopy())
	}

	return items
}

func (s *ClusterState) getSecret(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sec, ok := s.secrets[secretKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: secret not found: "+namespace+"/"+name)

		return
	}

	s.writeObject(w, r, sec.DeepCopy())
}

func (s *ClusterState) updateSecret(w http.ResponseWriter, r *http.Request, namespace, name string) {
	var in corev1.Secret
	if !readJSON(w, r, &in) {
		return
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if rejectUpdateMismatch(w, in.Name, in.Namespace, name, namespace) {
		return
	}

	mergeStringData(&in)

	key := secretKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.secrets[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: secret not found: "+key)

		return
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = cur.TypeMeta
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if in.Type == "" {
		in.Type = cur.Type
	}

	if rejectNewFinalizers(w, "", "Secret", cur, &in) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	sec := in
	if finalizersDrained(&sec.ObjectMeta) {
		delete(s.secrets, key)
		s.wSecrets.publish(EventDeleted, namespace, *sec.DeepCopy())
	} else {
		s.secrets[key] = &sec
		s.wSecrets.publish(EventModified, namespace, *sec.DeepCopy())
	}

	k8sstatus.WriteJSON(w, http.StatusOK, &sec)
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
//
//nolint:dupl // see comment above.
func (s *ClusterState) patchSecret(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := secretKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.secrets[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if r.Header.Get("Content-Type") == contentTypeApplyPatch {
			in, aok := serverSideApplyTyped(s, w, r, apiVersionV1,
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if !aok {
				return
			}

			in.Name = name
			s.createSecretLocked(w, r, namespace, in)

			return
		}

		k8sstatus.WriteNotFound(w, "k8s api: secret not found: "+key)

		return
	}

	patched, ok := applyOrPatchTyped(s, w, r, apiVersionV1, cur)
	if !ok {
		return
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if rejectUpdateMismatch(w, patched.Name, patched.Namespace, name, namespace) {
		return
	}

	patched.ResourceVersion = s.rvForRequestLocked(r)

	if rejectNewFinalizers(w, "", "Secret", cur, patched) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.secrets, key)
		s.wSecrets.publish(EventDeleted, namespace, *patched.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	s.secrets[key] = patched
	s.wSecrets.publish(EventModified, namespace, *patched.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, patched)
}

func (s *ClusterState) deleteSecret(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := secretKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	sec, ok := s.secrets[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: secret not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "Secret", sec) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, sec.DeepCopy())

		return
	}

	// Finalizer-gated deletion: a Secret with finalizers goes Terminating and is
	// removed only when the last finalizer is dropped via update/patch.
	s.applyPropagationLocked(r, "", "Secret", sec)

	if s.markForDeletion(&sec.ObjectMeta) {
		sec.ResourceVersion = s.nextClusterRVLocked()
		s.wSecrets.publish(EventModified, namespace, *sec.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, sec.DeepCopy())

		return
	}

	delete(s.secrets, key)
	s.wSecrets.publish(EventDeleted, namespace, *sec.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, sec.DeepCopy())
}

func secretKey(namespace, name string) string {
	return namespace + "/" + name
}

// mergeStringData implements the apiserver's convenience-field behavior: any
// keys in StringData are byte-encoded and copied into Data, overwriting on
// conflict. StringData is then cleared from the persisted object, so clients
// reading the Secret back see everything in Data, base64-encoded on the
// wire by encoding/json's default []byte handling.
func mergeStringData(sec *corev1.Secret) {
	if len(sec.StringData) == 0 {
		return
	}

	if sec.Data == nil {
		sec.Data = make(map[string][]byte, len(sec.StringData))
	}

	for k, v := range sec.StringData {
		sec.Data[k] = []byte(v)
	}

	sec.StringData = nil
}
