package kubernetes

import (
	"reflect"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation/field"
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

// doDeployments serves /apis/apps/v1/{namespaces/{ns}/deployments|
// deployments}.
func (s *ClusterState) doDeployments(req *Request) (*Result, error) {
	return s.doNamespaced(req, &namespacedKind{
		group: apiGroupApps, plural: resourceDeployments, item: "deployment item",
		list: s.listDeployments, create: s.createDeployment, get: s.getDeployment,
		update: s.updateDeployment, patch: s.patchDeployment, del: s.deleteDeployment,
	})
}

func (s *ClusterState) createDeployment(req *Request, namespace string) (*Result, error) {
	var in appsv1.Deployment
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.createDeploymentLocked(req, namespace, &in)
}

// createDeploymentLocked persists a new Deployment and reconciles it. The caller
// holds s.mu. Shared by the POST create path and server-side apply-create.
func (s *ClusterState) createDeploymentLocked(req *Request, namespace string, in *appsv1.Deployment) (*Result, error) {
	if in.Name == "" {
		return nil, badRequest("deployment: metadata.name is required")
	}

	if err := urlMismatch("", in.Namespace, "", namespace); err != nil {
		return nil, err
	}

	in.Namespace = namespace

	key := deploymentKey(namespace, in.Name)

	if _, ok := s.deployments[key]; ok {
		return nil, objectAlreadyExists(apiGroupApps, resourceDeployments, in.Name)
	}

	s.stamp(&in.ObjectMeta, req)
	in.TypeMeta = metav1.TypeMeta{Kind: "Deployment", APIVersion: "apps/v1"}
	in.Generation = 1

	if err := s.admission(req, opCreate, gvrDeployments(), in); err != nil {
		return nil, err
	}

	if err := invalidFields("Deployment", apiGroupApps, in.Name, validateDeploymentSelector(in)); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy(), Created: true}, nil
	}

	dep := *in
	s.deployments[key] = &dep
	// Reconcile: materialize Running Pods and populate status + Service
	// endpoints so the deployment is actually "up", not just stored.
	s.reconcileDeploymentLocked(&dep)
	s.wDeployments.publish(EventAdded, namespace, *dep.DeepCopy())

	return &Result{Object: dep.DeepCopy(), Created: true}, nil
}

// validateDeploymentSelector refuses a selector that doesn't match the labels of
// the pod template, as the apiserver does (ValidateDeploymentSpec). A missing
// selector is not checked here.
func validateDeploymentSelector(dep *appsv1.Deployment) field.ErrorList {
	if dep.Spec.Selector == nil {
		return nil
	}

	spec := field.NewPath("spec")
	lbls := dep.Spec.Template.Labels
	errs := metav1validation.ValidateLabelSelector(dep.Spec.Selector,
		metav1validation.LabelSelectorValidationOptions{}, spec.Child("selector"))

	if len(dep.Spec.Selector.MatchLabels)+len(dep.Spec.Selector.MatchExpressions) == 0 {
		errs = append(errs, field.Invalid(spec.Child("selector"), dep.Spec.Selector, "empty selector is invalid for deployment"))
	}

	selector, err := metav1.LabelSelectorAsSelector(dep.Spec.Selector)
	if err != nil {
		errs = append(errs, field.Invalid(spec.Child("selector"), dep.Spec.Selector, "invalid label selector"))
	} else if !selector.Matches(labels.Set(lbls)) {
		errs = append(errs, field.Invalid(spec.Child("template", "metadata", "labels"), lbls,
			"`selector` does not match template `labels`"))
	}

	return errs
}

func (s *ClusterState) listDeployments(req *Request, namespace string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, err := typedPage(s, s.collectDeploymentsLocked(namespace), req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&appsv1.DeploymentList{
		TypeMeta: metav1.TypeMeta{Kind: "DeploymentList", APIVersion: "apps/v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}), nil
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

func (s *ClusterState) getDeployment(_ *Request, namespace, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	dep, ok := s.deployments[deploymentKey(namespace, name)]
	if !ok {
		return nil, objectNotFound(apiGroupApps, resourceDeployments, name)
	}

	return typedObject(dep.DeepCopy()), nil
}

func (s *ClusterState) updateDeployment(req *Request, namespace, name string) (*Result, error) {
	var in appsv1.Deployment
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if err := updateMismatch(in.Name, in.Namespace, name, namespace); err != nil {
		return nil, err
	}

	key := deploymentKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.deployments[key]
	if !ok {
		return nil, objectNotFound(apiGroupApps, resourceDeployments, name)
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForLocked(req)
	in.TypeMeta = cur.TypeMeta
	in.Generation = generationFor(cur.Generation, &in.Spec, &cur.Spec)
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if err := newFinalizersError(apiGroupApps, "Deployment", cur, &in); err != nil {
		return nil, err
	}

	if err := deploymentUpdateError(cur, &in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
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

	return &Result{Object: dep.DeepCopy()}, nil
}

func (s *ClusterState) patchDeployment(req *Request, namespace, name string) (*Result, error) {
	key := deploymentKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.deployments[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if req.PatchType == contentTypeApplyPatch {
			in, err := applyTypedObject(s, req, apiVersionAppsV1,
				&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if err != nil {
				return nil, err
			}

			in.Name = name

			return s.createDeploymentLocked(req, namespace, in)
		}

		return nil, objectNotFound(apiGroupApps, resourceDeployments, name)
	}

	patched, err := applyOrPatch(s, req, apiVersionAppsV1, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.Name, patched.Namespace, name, namespace); err != nil {
		return nil, err
	}

	patched.ResourceVersion = s.rvForLocked(req)
	patched.Generation = generationFor(cur.Generation, &patched.Spec, &cur.Spec)

	if err := newFinalizersError(apiGroupApps, "Deployment", cur, patched); err != nil {
		return nil, err
	}

	if err := deploymentUpdateError(cur, patched); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: patched.DeepCopy()}, nil
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.deployments, key)
		s.collectGarbageLocked(patched.UID)
		s.wDeployments.publish(EventDeleted, namespace, *patched.DeepCopy())

		return &Result{Object: patched.DeepCopy()}, nil
	}

	s.deployments[key] = patched
	s.reconcileDeploymentLocked(patched)
	s.wDeployments.publish(EventModified, namespace, *patched.DeepCopy())

	return &Result{Object: patched.DeepCopy()}, nil
}

// deploymentUpdateError answers 422, as the apiserver does, to an update or
// patch whose selector doesn't match the pod template or is a new one. A change
// of only the selector breaks both rules and gets both causes.
func deploymentUpdateError(cur, next *appsv1.Deployment) error {
	errs := append(validateDeploymentSelector(next),
		validation.ValidateImmutableField(next.Spec.Selector, cur.Spec.Selector, field.NewPath("spec", "selector"))...)

	return invalidFields("Deployment", apiGroupApps, cur.Name, errs)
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

func (s *ClusterState) deleteDeployment(req *Request, namespace, name string) (*Result, error) {
	key := deploymentKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	dep, ok := s.deployments[key]
	if !ok {
		return nil, objectNotFound(apiGroupApps, resourceDeployments, name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, "Deployment", dep); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: dep.DeepCopy()}, nil
	}

	// Finalizer-gated deletion: a Deployment with finalizers goes Terminating and
	// is removed only when the last finalizer is dropped via update/patch.
	s.propagateLocked(&req.Options.Delete, apiGroupApps, "Deployment", dep)

	if s.markForDeletion(&dep.ObjectMeta) {
		dep.ResourceVersion = s.nextClusterRVLocked()
		s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())

		return &Result{Object: dep.DeepCopy()}, nil
	}

	delete(s.deployments, key)
	// Cascade: garbage-collect the Pods this Deployment owns.
	s.collectGarbageLocked(dep.UID)
	s.wDeployments.publish(EventDeleted, namespace, *dep.DeepCopy())

	return &Result{Object: dep.DeepCopy()}, nil
}

func deploymentKey(namespace, name string) string {
	return namespace + "/" + name
}
