package kubernetes

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// reapRegistryObjectLocked deletes one registry object with the same
// finalizer-gating and teardown a direct DELETE performs (registryDelete): a
// finalizer-bearing object goes Terminating (MODIFIED event), otherwise it is
// torn down (owned-child cascade + quota release) and a DELETED event is
// published. Used by the StatefulSet whenScaled=Delete PVC reap, where the
// namespace lives on so quota must stay accurate. Callers hold s.mu.
func (s *ClusterState) reapRegistryObjectLocked(store *registryStore, key string, obj *unstructured.Unstructured) {
	if s.markForDeletionUnstructured(obj) {
		s.stampRegistryRVLocked(obj)
		store.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())

		return
	}

	s.stampRegistryRVLocked(obj)
	s.teardownRegistryObjectLocked(store, key, obj)
	store.watch.publish(EventDeleted, obj.GetNamespace(), *obj.DeepCopy())
}

func ownedBy(refs []metav1.OwnerReference, owner types.UID) bool {
	for _, ref := range refs {
		if ref.UID == owner {
			return true
		}
	}

	return false
}

// registrySubresource serves the /status and /scale subresources for a
// registry-backed kind that declares them.
func (s *ClusterState) registrySubresource(st *registryStore, req *Request) (*Result, error) {
	switch req.Subresource {
	case subresourceStatus:
		if !st.def.hasStatus {
			return nil, notFound("k8s api: " + st.def.kind + " has no status subresource")
		}

		return s.registryStatus(st, req)
	case subresourceScale:
		if !st.def.hasScale {
			return nil, notFound("k8s api: " + st.def.kind + " has no scale subresource")
		}

		return s.registryScale(st, req)
	default:
		return nil, notFound("k8s api: subresource not implemented: " + req.Subresource)
	}
}

// lockedItem takes s.mu and returns the named object, or 404 with the lock
// released. On success the caller releases s.mu.
func (s *ClusterState) lockedItem(st *registryStore, req *Request) (*unstructured.Unstructured, error) {
	s.mu.Lock()

	cur, ok := st.items[objKey(req.Namespace, req.Name)]
	if !ok {
		s.mu.Unlock()

		return nil, notFound("k8s api: " + st.def.kind + " not found: " + objKey(req.Namespace, req.Name))
	}

	return cur, nil
}

func (s *ClusterState) registryStatus(st *registryStore, req *Request) (*Result, error) {
	cur, err := s.lockedItem(st, req)
	if err != nil {
		return nil, err
	}
	defer s.mu.Unlock()

	if req.dryRun() && req.Verb != VerbGet {
		return dryRunSubresource(req, cur)
	}

	var in *unstructured.Unstructured

	switch req.Verb {
	case VerbGet:
		return &Result{Object: st.present(cur)}, nil
	case VerbUpdate:
		if in, err = statusUpdate(req); err != nil {
			return nil, err
		}
	case VerbPatch:
		if in, err = applyUnstructuredPatch(req, cur); err != nil {
			return nil, err
		}
	default:
		return nil, methodNotAllowed("k8s api: status subresource: method not allowed: " + req.method())
	}

	// Only the status stanza moves through /status; spec and metadata stay.
	status, _, _ := unstructured.NestedFieldCopy(in.Object, "status")
	_ = unstructured.SetNestedField(cur.Object, status, "status")
	s.stampRegistryRVLocked(cur)
	st.watch.publish(EventModified, cur.GetNamespace(), *cur.DeepCopy())

	return &Result{Object: st.present(cur)}, nil
}

// statusUpdate decodes the object a PUT to /status carries, whose name and
// namespace must be the URL's.
func statusUpdate(req *Request) (*unstructured.Unstructured, error) {
	in := &unstructured.Unstructured{}
	if err := decodeObject(req.Body, in); err != nil {
		return nil, err
	}

	if err := urlMismatch(in.GetName(), in.GetNamespace(), req.Name, req.Namespace); err != nil {
		return nil, err
	}

	return in, nil
}

func (s *ClusterState) registryScale(st *registryStore, req *Request) (*Result, error) {
	cur, err := s.lockedItem(st, req)
	if err != nil {
		return nil, err
	}
	defer s.mu.Unlock()

	if req.dryRun() && req.Verb != VerbGet {
		return dryRunSubresource(req, cur)
	}

	switch req.Verb {
	case VerbGet:
		return &Result{Object: scaleFor(cur)}, nil
	case VerbUpdate, VerbPatch:
		replicas, err := scaleReplicas(req, cur)
		if err != nil {
			return nil, err
		}

		prev, _, _ := unstructured.NestedInt64(cur.Object, "spec", "replicas")
		_ = unstructured.SetNestedField(cur.Object, replicas, "spec", "replicas")
		// Only bump generation on an actual spec change, matching registryUpdate/
		// registryPatch. An idempotent scale to the current count must not make
		// a controller see a spurious generation != observedGeneration.
		if replicas != prev {
			cur.SetGeneration(cur.GetGeneration() + 1)
		}

		s.stampRegistryRVLocked(cur)

		s.reconcileRegistryLocked(st, cur)

		st.watch.publish(EventModified, cur.GetNamespace(), *cur.DeepCopy())

		return &Result{Object: scaleFor(cur)}, nil
	default:
		return nil, methodNotAllowed("k8s api: scale subresource: method not allowed: " + req.method())
	}
}

// scaleFor builds the autoscaling/v1 Scale representation of obj from its
// spec.replicas, the shape kubectl scale and HPA read/write.
func scaleFor(obj *unstructured.Unstructured) *unstructured.Unstructured {
	replicas, _, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas")

	scale := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "autoscaling/v1",
		"kind":       "Scale",
		"metadata": map[string]any{
			"name":              obj.GetName(),
			"namespace":         obj.GetNamespace(),
			"uid":               string(obj.GetUID()),
			"resourceVersion":   obj.GetResourceVersion(),
			"creationTimestamp": nil,
		},
		"spec":   map[string]any{"replicas": replicas},
		"status": map[string]any{"replicas": replicas},
	}}

	return scale
}

// scaleReplicas reads the desired replica count from an update (a full Scale
// object) or a patch (merged onto the current Scale).
func scaleReplicas(req *Request, cur *unstructured.Unstructured) (int64, error) {
	if req.Verb == VerbUpdate {
		in := &unstructured.Unstructured{}
		if err := decodeObject(req.Body, in); err != nil {
			return 0, err
		}

		if err := urlMismatch(in.GetName(), in.GetNamespace(), cur.GetName(), cur.GetNamespace()); err != nil {
			return 0, err
		}

		replicas, _, _ := unstructured.NestedInt64(in.Object, "spec", "replicas")

		return replicas, nil
	}

	merged, err := applyUnstructuredPatch(req, scaleFor(cur))
	if err != nil {
		return 0, err
	}

	replicas, _, _ := unstructured.NestedInt64(merged.Object, "spec", "replicas")

	return replicas, nil
}

// reconcileRegistryLocked runs the kind's controller, which creates nothing
// for an owner that is being deleted. Callers hold s.mu.
func (s *ClusterState) reconcileRegistryLocked(st *registryStore, obj *unstructured.Unstructured) {
	if st.def.reconcile != nil && obj.GetDeletionTimestamp() == nil {
		st.def.reconcile(s, obj)
	}
}

// dryRunSubresource answers a dry-run write to /status or /scale with the
// result on a copy, persisting nothing. Callers hold s.mu.
func dryRunSubresource(req *Request, cur *unstructured.Unstructured) (*Result, error) {
	out := cur.DeepCopy()

	if req.Verb != VerbUpdate && req.Verb != VerbPatch {
		return nil, methodNotAllowed("k8s api: subresource: method not allowed: " + req.method())
	}

	if req.Subresource == subresourceScale {
		replicas, err := scaleReplicas(req, out)
		if err != nil {
			return nil, err
		}

		_ = unstructured.SetNestedField(out.Object, replicas, "spec", "replicas")

		return &Result{Object: scaleFor(out)}, nil
	}

	in := &unstructured.Unstructured{}

	if req.Verb == VerbUpdate {
		if err := decodeObject(req.Body, in); err != nil {
			return nil, err
		}
	} else {
		var err error
		if in, err = applyUnstructuredPatch(req, out); err != nil {
			return nil, err
		}
	}

	status, _, _ := unstructured.NestedFieldCopy(in.Object, "status")
	_ = unstructured.SetNestedField(out.Object, status, "status")

	return &Result{Object: out}, nil
}
