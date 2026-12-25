package kubernetes

import (
	"net/http"
	"reflect"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// apiGroupApps is the API group Deployments (and other workload controllers)
// live under: /apis/apps/v1/...
const apiGroupApps = "apps"

// apiVersionAppsV1 is the group/version Deployments report in managedFields.
const apiVersionAppsV1 = apiGroupApps + "/" + apiVersionV1

// resourceDeployments is the plural resource segment for Deployments.
const resourceDeployments = "deployments"

// resourcePods is the pods resource path segment, shared by the typed dispatch
// and the pod subresource (log/exec) router.
const resourcePods = "pods"

// kindPod is the Pod object Kind, used in TypeMeta/ObjectReference and kind
// dispatch across the package.
const kindPod = "Pod"

// serveDeployments dispatches /apis/apps/v1/{namespaces/{ns}/deployments|
// deployments} requests. Deployments are the first apps/v1 resource so the
// route group check is different from the core/v1 handlers.
func (s *ClusterState) serveDeployments(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != apiGroupApps || route.APIVersion != apiVersionV1 {
		k8sstatus.WriteNotFound(w, "k8s api: deployments are only served at /apis/apps/v1")

		return
	}

	if route.Namespace == "" {
		if r.Method != http.MethodGet {
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: deployments cluster-wide: method not allowed: "+r.Method)

			return
		}

		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchDeployments(w, r, "")

			return
		}

		s.listDeploymentsAllNamespaces(w, r)

		return
	}

	if !s.namespaceExists(route.Namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		s.serveDeploymentCollection(w, r, route.Namespace)

		return
	}

	s.serveDeploymentItem(w, r, route.Namespace, route.Name)
}

func (s *ClusterState) serveDeploymentCollection(w http.ResponseWriter, r *http.Request, namespace string) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchDeployments(w, r, namespace)

			return
		}

		s.listDeployments(w, r, namespace)
	case http.MethodPost:
		s.createDeployment(w, r, namespace)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: deployments collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) watchDeployments(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wDeployments, namespace, apiVersionAppsV1, "Deployment",
		func() []appsv1.Deployment { return s.collectDeploymentsLocked(namespace) })
}

func (s *ClusterState) serveDeploymentItem(w http.ResponseWriter, r *http.Request, namespace, name string) {
	switch r.Method {
	case http.MethodGet:
		s.getDeployment(w, r, namespace, name)
	case http.MethodPut:
		s.updateDeployment(w, r, namespace, name)
	case http.MethodPatch:
		s.patchDeployment(w, r, namespace, name)
	case http.MethodDelete:
		s.deleteDeployment(w, r, namespace, name)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: deployment item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) createDeployment(w http.ResponseWriter, r *http.Request, namespace string) {
	var in appsv1.Deployment
	if !readJSON(w, r, &in) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.createDeploymentLocked(w, r, namespace, &in)
}

// createDeploymentLocked persists a new Deployment and reconciles it. The caller
// holds s.mu. Shared by the POST create path and server-side apply-create.
func (s *ClusterState) createDeploymentLocked(w http.ResponseWriter, r *http.Request, namespace string, in *appsv1.Deployment) {
	if in.Name == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: deployment: metadata.name is required")

		return
	}

	if rejectURLMismatch(w, "", in.Namespace, "", namespace) {
		return
	}

	in.Namespace = namespace

	key := deploymentKey(namespace, in.Name)

	if _, ok := s.deployments[key]; ok {
		k8sstatus.WriteAlreadyExists(w, "k8s api: deployment already exists: "+key)

		return
	}

	s.stamp(&in.ObjectMeta, r)
	in.TypeMeta = metav1.TypeMeta{Kind: "Deployment", APIVersion: "apps/v1"}
	in.Generation = 1

	if handled := s.admit(w, opCreate, gvrDeployments(), in); handled {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusCreated, in)

		return
	}

	dep := *in
	s.deployments[key] = &dep
	// Reconcile: materialize Running Pods and populate status + Service
	// endpoints so the deployment is actually "up", not just stored.
	s.reconcileDeploymentLocked(&dep)
	s.wDeployments.publish(EventAdded, namespace, *dep.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusCreated, &dep)
}

func (s *ClusterState) listDeployments(w http.ResponseWriter, r *http.Request, namespace string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectDeploymentsLocked(namespace), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &appsv1.DeploymentList{
		TypeMeta: metav1.TypeMeta{Kind: "DeploymentList", APIVersion: "apps/v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) listDeploymentsAllNamespaces(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectDeploymentsLocked(""), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &appsv1.DeploymentList{
		TypeMeta: metav1.TypeMeta{Kind: "DeploymentList", APIVersion: "apps/v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) collectDeploymentsLocked(namespace string) []appsv1.Deployment {
	keys := make([]string, 0, len(s.deployments))

	for k := range s.deployments {
		if namespace == "" || strings.HasPrefix(k, namespace+"/") {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	items := make([]appsv1.Deployment, 0, len(keys))
	for _, k := range keys {
		items = append(items, *s.deployments[k].DeepCopy())
	}

	return items
}

func (s *ClusterState) getDeployment(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	dep, ok := s.deployments[deploymentKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: deployment not found: "+namespace+"/"+name)

		return
	}

	s.writeObject(w, r, dep.DeepCopy())
}

func (s *ClusterState) updateDeployment(w http.ResponseWriter, r *http.Request, namespace, name string) {
	var in appsv1.Deployment
	if !readJSON(w, r, &in) {
		return
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if rejectUpdateMismatch(w, in.Name, in.Namespace, name, namespace) {
		return
	}

	key := deploymentKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.deployments[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: deployment not found: "+key)

		return
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = cur.TypeMeta
	in.Generation = generationFor(cur.Generation, &in.Spec, &cur.Spec)
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if rejectNewFinalizers(w, apiGroupApps, "Deployment", cur, &in) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	dep := in
	if finalizersDrained(&dep.ObjectMeta) {
		delete(s.deployments, key)
		s.collectGarbageLocked(dep.UID)
		s.wDeployments.publish(EventDeleted, namespace, *dep.DeepCopy())
	} else {
		s.deployments[key] = &dep
		s.reconcileDeploymentLocked(&dep)
		s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())
	}

	k8sstatus.WriteJSON(w, http.StatusOK, &dep)
}

func (s *ClusterState) patchDeployment(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := deploymentKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.deployments[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if r.Header.Get("Content-Type") == contentTypeApplyPatch {
			in, aok := serverSideApplyTyped(s, w, r, apiVersionAppsV1,
				&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if !aok {
				return
			}

			in.Name = name
			s.createDeploymentLocked(w, r, namespace, in)

			return
		}

		k8sstatus.WriteNotFound(w, "k8s api: deployment not found: "+key)

		return
	}

	patched, ok := applyOrPatchTyped(s, w, r, apiVersionAppsV1, cur)
	if !ok {
		return
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if rejectUpdateMismatch(w, patched.Name, patched.Namespace, name, namespace) {
		return
	}

	patched.ResourceVersion = s.rvForRequestLocked(r)
	patched.Generation = generationFor(cur.Generation, &patched.Spec, &cur.Spec)

	if rejectNewFinalizers(w, apiGroupApps, "Deployment", cur, patched) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.deployments, key)
		s.collectGarbageLocked(patched.UID)
		s.wDeployments.publish(EventDeleted, namespace, *patched.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	s.deployments[key] = patched
	s.reconcileDeploymentLocked(patched)
	s.wDeployments.publish(EventModified, namespace, *patched.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, patched)
}

// generationFor advances metadata.generation only when the spec actually
// changed, matching apiserver semantics (and the registry path) so an
// observedGeneration comparison is meaningful.
func generationFor(cur int64, newSpec, oldSpec *appsv1.DeploymentSpec) int64 {
	if reflect.DeepEqual(newSpec, oldSpec) {
		return cur
	}

	return cur + 1
}

func (s *ClusterState) deleteDeployment(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := deploymentKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	dep, ok := s.deployments[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: deployment not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "Deployment", dep) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, dep.DeepCopy())

		return
	}

	// Finalizer-gated deletion: a Deployment with finalizers goes Terminating and
	// is removed only when the last finalizer is dropped via update/patch.
	s.applyPropagationLocked(r, apiGroupApps, "Deployment", dep)

	if s.markForDeletion(&dep.ObjectMeta) {
		dep.ResourceVersion = s.nextClusterRVLocked()
		s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, dep.DeepCopy())

		return
	}

	delete(s.deployments, key)
	// Cascade: garbage-collect the Pods this Deployment owns.
	s.collectGarbageLocked(dep.UID)
	s.wDeployments.publish(EventDeleted, namespace, *dep.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, dep.DeepCopy())
}

func deploymentKey(namespace, name string) string {
	return namespace + "/" + name
}
