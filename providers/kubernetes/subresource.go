package kubernetes

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// serveSubresource dispatches subresource requests for the typed handlers
// (registry-backed kinds serve theirs through the engine). Only
// the typed Deployment exposes /scale and /status; anything else is a 404,
// matching a real apiserver's response for a nonexistent subresource.
func (s *ClusterState) serveSubresource(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup == "" && route.Resource == resourcePods {
		s.servePodSubresource(w, r, route)

		return
	}

	if route.APIGroup == apiGroupApps && route.Resource == resourceDeployments {
		switch route.Subresource {
		case subresourceScale:
			s.deploymentScale(w, r, route.Namespace, route.Name)

			return
		case subresourceStatus:
			s.deploymentStatus(w, r, route.Namespace, route.Name)

			return
		}
	}

	k8sstatus.WriteNotFound(w, "k8s api: subresource not implemented: "+route.Resource+"/"+route.Name+"/"+route.Subresource)
}

func (s *ClusterState) deploymentScale(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dep, ok := s.deployments[deploymentKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: deployment not found: "+deploymentKey(namespace, name))

		return
	}

	switch r.Method {
	case http.MethodGet:
		k8sstatus.WriteJSON(w, http.StatusOK, deploymentScaleObject(dep))
	case http.MethodPut, http.MethodPatch:
		replicas, done := s.readScaleReplicas(w, r, dep)
		if done {
			return
		}

		if isDryRun(r) {
			out := dep.DeepCopy()
			out.Spec.Replicas = &replicas
			k8sstatus.WriteJSON(w, http.StatusOK, deploymentScaleObject(out))

			return
		}

		dep.Spec.Replicas = &replicas
		dep.ResourceVersion = s.nextClusterRVLocked()
		s.reconcileDeploymentLocked(dep)
		s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, deploymentScaleObject(dep))
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: deployments/scale: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) deploymentStatus(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dep, ok := s.deployments[deploymentKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: deployment not found: "+deploymentKey(namespace, name))

		return
	}

	switch r.Method {
	case http.MethodGet:
		k8sstatus.WriteJSON(w, http.StatusOK, dep.DeepCopy())
	case http.MethodPut:
		var in appsv1.Deployment
		if !readJSON(w, r, &in) {
			return
		}

		if rejectURLMismatch(w, in.Name, in.Namespace, name, namespace) {
			return
		}

		if isDryRun(r) {
			dep = dep.DeepCopy()
			dep.Status = in.Status
			k8sstatus.WriteJSON(w, http.StatusOK, dep)

			return
		}

		dep.Status = in.Status
		dep.ResourceVersion = s.nextClusterRVLocked()
		s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, dep.DeepCopy())
	case http.MethodPatch:
		patched, pok := applyJSONPatch(w, r, dep)
		if !pok {
			return
		}
		// Only the status stanza is persisted through /status.
		if isDryRun(r) {
			dep = dep.DeepCopy()
			dep.Status = patched.Status
			k8sstatus.WriteJSON(w, http.StatusOK, dep)

			return
		}

		dep.Status = patched.Status
		dep.ResourceVersion = s.nextClusterRVLocked()
		s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, dep.DeepCopy())
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: deployments/status: method not allowed: "+r.Method)
	}
}

// deploymentScaleObject projects a Deployment onto the autoscaling/v1 Scale
// shape kubectl scale and the HPA read/write.
func deploymentScaleObject(dep *appsv1.Deployment) *autoscalingv1.Scale {
	var replicas int32 = 1
	if dep.Spec.Replicas != nil {
		replicas = *dep.Spec.Replicas
	}

	return &autoscalingv1.Scale{
		TypeMeta: metav1.TypeMeta{Kind: "Scale", APIVersion: "autoscaling/v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name:            dep.Name,
			Namespace:       dep.Namespace,
			UID:             dep.UID,
			ResourceVersion: dep.ResourceVersion,
		},
		Spec:   autoscalingv1.ScaleSpec{Replicas: replicas},
		Status: autoscalingv1.ScaleStatus{Replicas: dep.Status.Replicas},
	}
}

// readScaleReplicas parses the desired replica count from a PUT (full Scale) or
// a PATCH (merged onto the current Scale). The bool is true when a wire error
// was already written.
func (*ClusterState) readScaleReplicas(w http.ResponseWriter, r *http.Request, dep *appsv1.Deployment) (int32, bool) {
	if r.Method == http.MethodPut {
		var in autoscalingv1.Scale
		if !readJSON(w, r, &in) {
			return 0, true
		}

		if rejectURLMismatch(w, in.Name, in.Namespace, dep.Name, dep.Namespace) {
			return 0, true
		}

		return in.Spec.Replicas, false
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: read scale patch: "+err.Error())

		return 0, true
	}

	cur, err := json.Marshal(deploymentScaleObject(dep))
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: marshal scale: "+err.Error())

		return 0, true
	}

	// Route through the shared patch dispatcher so the typed /scale honors
	// merge, strategic-merge, and JSONPatch: the same set the registry /scale
	// accepts (the two scale paths must not diverge).
	merged, err := applyPatchBytes(r.Header.Get("Content-Type"), cur, body, &autoscalingv1.Scale{})
	if err != nil {
		k8sstatus.WriteError(w, err)

		return 0, true
	}

	var scale autoscalingv1.Scale
	if err := json.Unmarshal(merged, &scale); err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: decode patched scale: "+err.Error())

		return 0, true
	}

	return scale.Spec.Replicas, false
}

// HTTP adapters the typed handlers use until they move to the engine: each
// reads the request, calls the engine helper and writes its error.

// patchRequest is the engine form of a typed patch request.
func patchRequest(r *http.Request) (*Request, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, badRequest("k8s api: read patch body: " + err.Error())
	}

	q := r.URL.Query()

	return &Request{
		PatchType: r.Header.Get("Content-Type"),
		Body:      body,
		Options: Options{
			FieldManager: q.Get("fieldManager"),
			Force:        q.Get("force") == watchQueryValue,
			UserAgent:    r.UserAgent(),
		},
	}, nil
}

// written writes err when it is set and reports whether it did.
func written(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}

	k8sstatus.WriteError(w, err)

	return true
}

func applyJSONPatch[T any](w http.ResponseWriter, r *http.Request, current *T) (*T, bool) {
	req, err := patchRequest(r)
	if written(w, err) {
		return nil, false
	}

	patched, err := patchTyped(req, current)

	return patched, !written(w, err)
}

func applyOrPatchTyped[T any](s *ClusterState, w http.ResponseWriter, r *http.Request, apiVersion string, cur *T) (*T, bool) {
	req, err := patchRequest(r)
	if written(w, err) {
		return nil, false
	}

	patched, err := applyOrPatch(s, req, apiVersion, cur)

	return patched, !written(w, err)
}

func serverSideApplyTyped[T any](s *ClusterState, w http.ResponseWriter, r *http.Request, apiVersion string, cur *T) (*T, bool) {
	req, err := patchRequest(r)
	if written(w, err) {
		return nil, false
	}

	merged, err := applyTypedObject(s, req, apiVersion, cur)

	return merged, !written(w, err)
}

func updateFieldManager(r *http.Request) string {
	return updateManager(&Options{FieldManager: r.URL.Query().Get("fieldManager"), UserAgent: r.UserAgent()})
}

func isDryRun(r *http.Request) bool {
	return dryRunAll(r.URL.Query()[queryDryRun])
}

func rejectURLMismatch(w http.ResponseWriter, bodyName, bodyNamespace, urlName, urlNamespace string) bool {
	return written(w, urlMismatch(bodyName, bodyNamespace, urlName, urlNamespace))
}

func rejectUpdateMismatch(w http.ResponseWriter, bodyName, bodyNamespace, urlName, urlNamespace string) bool {
	return written(w, updateMismatch(bodyName, bodyNamespace, urlName, urlNamespace))
}

func rejectNewFinalizers(w http.ResponseWriter, group, kind string, cur, next metav1.Object) bool {
	return written(w, newFinalizersError(group, kind, cur, next))
}

// deleteOptionsFrom returns the DeleteOptions the server stored on r.
func deleteOptionsFrom(r *http.Request) metav1.DeleteOptions {
	opts, _ := deleteOptionsOf(r.Context())

	return opts
}

func checkPreconditions(w http.ResponseWriter, r *http.Request, kind string, obj metav1.Object) bool {
	var group string
	if route := parseRoute(r.URL.Path); route != nil {
		group = route.APIGroup
	}

	opts := deleteOptionsFrom(r)

	return !written(w, preconditionsError(&opts, group, kind, obj))
}

// listPage filters and pages a typed list by the request's selectors, limit
// and continue token.
func listPage[T any](s *ClusterState, items []T, w http.ResponseWriter, r *http.Request) (page []T, cont string, ok bool) {
	sel, err := s.parseSelection(r)
	if err != nil {
		k8sstatus.WriteBadRequest(w, err.Error())

		return nil, "", false
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get(queryLimit))

	page, cont, err = pageOf(items, sel, limit, r.URL.Query().Get(queryContinue))

	return page, cont, !written(w, err)
}
