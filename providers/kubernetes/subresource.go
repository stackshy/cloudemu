package kubernetes

import (
	"encoding/json"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Subresources every kind may have.
const (
	subresourceStatus = "status"
	subresourceScale  = "scale"
)

// Pod subresources. log answers synthetic output and portforward a typed
// "not implemented".
const (
	subresourcePodLog         = "log"
	subresourcePodExec        = "exec"
	subresourcePodAttach      = "attach"
	subresourcePodPortForward = "portforward"
)

// doTypedSubresource serves the subresources of the typed kinds
// (registry-backed kinds serve theirs through the generic handler). Pods
// serve log, eviction and the streaming ones; the typed Deployment serves
// /scale and /status. Anything else is a 404, matching a real apiserver's
// response for a nonexistent subresource.
func (s *ClusterState) doTypedSubresource(req *Request) (*Result, error) {
	if req.Group == "" && req.Resource == resourcePods {
		return s.doPodSubresource(req)
	}

	if req.Group == apiGroupApps && req.Resource == resourceDeployments {
		switch req.Subresource {
		case subresourceScale:
			return s.deploymentScale(req, req.Namespace, req.Name)
		case subresourceStatus:
			return s.deploymentStatus(req, req.Namespace, req.Name)
		}
	}

	return nil, notFound("k8s api: subresource not implemented: " + req.Resource + "/" + req.Name + "/" + req.Subresource)
}

func (s *ClusterState) deploymentScale(req *Request, namespace, name string) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dep, ok := s.deployments[deploymentKey(namespace, name)]
	if !ok {
		return nil, notFound("k8s api: deployment not found: " + deploymentKey(namespace, name))
	}

	switch req.Verb {
	case VerbGet, VerbList:
		return &Result{Object: deploymentScaleObject(dep)}, nil
	case VerbUpdate, VerbPatch:
		replicas, err := scaleReplicasOf(req, dep)
		if err != nil {
			return nil, err
		}

		if req.dryRun() {
			out := dep.DeepCopy()
			out.Spec.Replicas = &replicas

			return &Result{Object: deploymentScaleObject(out)}, nil
		}

		dep.Spec.Replicas = &replicas
		dep.ResourceVersion = s.nextClusterRVLocked()
		s.reconcileDeploymentLocked(dep)
		s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())

		return &Result{Object: deploymentScaleObject(dep)}, nil
	default:
		return nil, methodNotAllowed("k8s api: deployments/scale: method not allowed: " + req.method())
	}
}

func (s *ClusterState) deploymentStatus(req *Request, namespace, name string) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dep, ok := s.deployments[deploymentKey(namespace, name)]
	if !ok {
		return nil, notFound("k8s api: deployment not found: " + deploymentKey(namespace, name))
	}

	var status appsv1.DeploymentStatus

	switch req.Verb {
	case VerbGet, VerbList:
		return &Result{Object: dep.DeepCopy()}, nil
	case VerbUpdate:
		var in appsv1.Deployment
		if err := decodeObject(req.Body, &in); err != nil {
			return nil, err
		}

		if err := urlMismatch(in.Name, in.Namespace, name, namespace); err != nil {
			return nil, err
		}

		status = in.Status
	case VerbPatch:
		patched, err := patchTyped(req, dep)
		if err != nil {
			return nil, err
		}

		status = patched.Status
	default:
		return nil, methodNotAllowed("k8s api: deployments/status: method not allowed: " + req.method())
	}

	// Only the status stanza is persisted through /status.
	if req.dryRun() {
		out := dep.DeepCopy()
		out.Status = status

		return &Result{Object: out}, nil
	}

	dep.Status = status
	dep.ResourceVersion = s.nextClusterRVLocked()
	s.wDeployments.publish(EventModified, namespace, *dep.DeepCopy())

	return &Result{Object: dep.DeepCopy()}, nil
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

// scaleReplicasOf parses the desired replica count from an update (a full
// Scale) or a patch (merged onto the current Scale).
func scaleReplicasOf(req *Request, dep *appsv1.Deployment) (int32, error) {
	if req.Verb == VerbUpdate {
		var in autoscalingv1.Scale
		if err := decodeObject(req.Body, &in); err != nil {
			return 0, err
		}

		if err := urlMismatch(in.Name, in.Namespace, dep.Name, dep.Namespace); err != nil {
			return 0, err
		}

		return in.Spec.Replicas, nil
	}

	cur, err := json.Marshal(deploymentScaleObject(dep))
	if err != nil {
		return 0, badRequest("k8s api: marshal scale: " + err.Error())
	}

	// Route through the shared patch dispatcher so the typed /scale honors
	// merge, strategic-merge, and JSONPatch: the same set the registry /scale
	// accepts (the two scale paths must not diverge).
	merged, err := applyPatchBytes(req.PatchType, cur, req.Body, &autoscalingv1.Scale{})
	if err != nil {
		return 0, err
	}

	var scale autoscalingv1.Scale
	if err := json.Unmarshal(merged, &scale); err != nil {
		return 0, badRequest("k8s api: decode patched scale: " + err.Error())
	}

	return scale.Spec.Replicas, nil
}
