package kubernetes

import (
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// doSecrets serves /api/v1/{namespaces/{ns}/secrets|secrets}.
func (s *ClusterState) doSecrets(req *Request) (*Result, error) {
	return s.doNamespaced(req, &namespacedKind{
		plural: resourceSecrets, item: "secret item",
		list: s.listSecrets, create: s.createSecret, get: s.getSecret,
		update: s.updateSecret, patch: s.patchSecret, del: s.deleteSecret,
	})
}

func (s *ClusterState) createSecret(req *Request, namespace string) (*Result, error) {
	var in corev1.Secret
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.createSecretLocked(req, namespace, &in)
}

// createSecretLocked persists a new Secret. The caller holds s.mu. Shared by the
// POST create path and server-side apply-create.
func (s *ClusterState) createSecretLocked(req *Request, namespace string, in *corev1.Secret) (*Result, error) {
	if in.Name == "" {
		return nil, badRequest("secret: metadata.name is required")
	}

	if err := urlMismatch("", in.Namespace, "", namespace); err != nil {
		return nil, err
	}

	in.Namespace = namespace

	mergeStringData(in)

	if err := invalidFields(kindSecret, kindSecret, in.Name, dataKeyErrors("data", in.Data)); err != nil {
		return nil, err
	}

	key := secretKey(namespace, in.Name)

	if _, ok := s.secrets[key]; ok {
		return nil, objectAlreadyExists("", resourceSecrets, in.Name)
	}

	s.stamp(&in.ObjectMeta, req)
	in.TypeMeta = metav1.TypeMeta{Kind: "Secret", APIVersion: "v1"}

	if in.Type == "" {
		in.Type = corev1.SecretTypeOpaque
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy(), Created: true}, nil
	}

	sec := *in
	s.secrets[key] = &sec
	s.wSecrets.publish(EventAdded, namespace, *sec.DeepCopy())

	return &Result{Object: sec.DeepCopy(), Created: true}, nil
}

func (s *ClusterState) listSecrets(req *Request, namespace string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, err := typedPage(s, s.collectSecretsLocked(namespace), req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&corev1.SecretList{
		TypeMeta: metav1.TypeMeta{Kind: "SecretList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}), nil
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

func (s *ClusterState) getSecret(_ *Request, namespace, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sec, ok := s.secrets[secretKey(namespace, name)]
	if !ok {
		return nil, objectNotFound("", resourceSecrets, name)
	}

	return typedObject(sec.DeepCopy()), nil
}

func (s *ClusterState) updateSecret(req *Request, namespace, name string) (*Result, error) {
	var in corev1.Secret
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if err := updateMismatch(in.Name, in.Namespace, name, namespace); err != nil {
		return nil, err
	}

	mergeStringData(&in)

	key := secretKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.secrets[key]
	if !ok {
		return nil, objectNotFound("", resourceSecrets, name)
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForLocked(req)
	in.TypeMeta = cur.TypeMeta
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if in.Type == "" {
		in.Type = cur.Type
	}

	if err := newFinalizersError("", "Secret", cur, &in); err != nil {
		return nil, err
	}

	if err := secretUpdateError(cur, &in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
	}

	sec := in
	if finalizersDrained(&sec.ObjectMeta) {
		delete(s.secrets, key)
		s.wSecrets.publish(EventDeleted, namespace, *sec.DeepCopy())
	} else {
		s.secrets[key] = &sec
		s.wSecrets.publish(EventModified, namespace, *sec.DeepCopy())
	}

	return &Result{Object: sec.DeepCopy()}, nil
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
//
//nolint:dupl // see comment above.
func (s *ClusterState) patchSecret(req *Request, namespace, name string) (*Result, error) {
	key := secretKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.secrets[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if req.PatchType == contentTypeApplyPatch {
			in, err := applyTypedObject(s, req, apiVersionV1,
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if err != nil {
				return nil, err
			}

			in.Name = name

			return s.createSecretLocked(req, namespace, in)
		}

		return nil, objectNotFound("", resourceSecrets, name)
	}

	patched, err := applyOrPatch(s, req, apiVersionV1, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.Name, patched.Namespace, name, namespace); err != nil {
		return nil, err
	}

	mergeStringData(patched)

	patched.ResourceVersion = s.rvForLocked(req)

	if err := newFinalizersError("", "Secret", cur, patched); err != nil {
		return nil, err
	}

	if err := secretUpdateError(cur, patched); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: patched.DeepCopy()}, nil
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.secrets, key)
		s.wSecrets.publish(EventDeleted, namespace, *patched.DeepCopy())

		return &Result{Object: patched.DeepCopy()}, nil
	}

	s.secrets[key] = patched
	s.wSecrets.publish(EventModified, namespace, *patched.DeepCopy())

	return &Result{Object: patched.DeepCopy()}, nil
}

// Delete flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
//
//nolint:dupl // see comment above.
func (s *ClusterState) deleteSecret(req *Request, namespace, name string) (*Result, error) {
	key := secretKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	sec, ok := s.secrets[key]
	if !ok {
		return nil, objectNotFound("", resourceSecrets, name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, "Secret", sec); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: sec.DeepCopy()}, nil
	}

	// Finalizer-gated deletion: a Secret with finalizers goes Terminating and is
	// removed only when the last finalizer is dropped via update/patch.
	s.propagateLocked(&req.Options.Delete, "", "Secret", sec)

	if s.markForDeletion(&sec.ObjectMeta) {
		sec.ResourceVersion = s.nextClusterRVLocked()
		s.wSecrets.publish(EventModified, namespace, *sec.DeepCopy())

		return &Result{Object: sec.DeepCopy()}, nil
	}

	delete(s.secrets, key)
	s.wSecrets.publish(EventDeleted, namespace, *sec.DeepCopy())

	return &Result{Object: sec.DeepCopy()}, nil
}

// secretUpdateError checks what may change in an update, and then the key names.
func secretUpdateError(cur, next *corev1.Secret) error {
	if err := secretImmutableError(cur, next); err != nil {
		return err
	}

	return invalidFields(kindSecret, kindSecret, next.Name, dataKeyErrors("data", next.Data))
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
