# Kubernetes

Create an EKS, AKS or GKE cluster in CloudEmu and you get a cluster you can use. `kubectl`, Helm, `client-go` and your operators work with it.

```bash
export AWS_ENDPOINT_URL=http://localhost:4566 AWS_DEFAULT_REGION=us-east-1
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test

aws eks create-cluster --name demo --role-arn arn:aws:iam::000000000000:role/eks \
  --resources-vpc-config subnetIds=<subnet A>,<subnet B>
aws eks update-kubeconfig --name demo

kubectl create deployment web --image=nginx --replicas=2
kubectl get pods
```

```console
NAME                        READY   STATUS    RESTARTS   AGE
web-77579c99f8-070ba3d3ed   1/1     Running   0          0s
web-77579c99f8-d55fab1897   1/1     Running   0          0s
```

(The two subnets have to exist, in two availability zones, as in AWS.)

The pods say they're running, but **no container ever starts**. There is an API server and controllers, and no kubelet. That's enough to test manifests, charts and controllers, and it's fast: a deployment is complete the moment you create it.

## What works

Controllers do their job on every write. A Deployment makes a ReplicaSet, and that makes pods. StatefulSets get their volumes, DaemonSets put one pod on each fitting node, Jobs complete, Services get endpoints. Rollout history and undo work. Delete an owner and what it owns goes too.

The scheduler is a real one. It looks at node selectors, taints, resource requests, affinity and topology spread, and a pod that fits nowhere stays `Pending` with a reason. You have one node to start with. `cloudemu serve --k8s-nodes 4` gives a cluster four, and you can add or remove nodes while it runs.

These limits are enforced: object counts of a ResourceQuota, LimitRanges, PodDisruptionBudgets on eviction, finalizers and grace periods.

Custom resources work as soon as you create their CRD. So do watches, selectors, paging, server-side apply with its conflicts, `--dry-run=server` and `kubectl top` (with made-up numbers). A HorizontalPodAutoscaler scales on those numbers.

## What doesn't

- `kubectl logs`, `exec` and `attach` answer with a line that says it isn't real. No command runs. `port-forward` fails.
- RBAC and NetworkPolicy objects are stored, but nothing is blocked by them. You can ask whether a user may do something with a SubjectAccessReview. `kubectl auth can-i` doesn't work.
- Custom resources aren't checked against the schema in their CRD.
- Server-side apply treats a list as one field, so two managers can't own different entries of it.
- Admission webhooks are stored and not called. From Go you can turn them on with `APIServer.SetAdmissionEnabled`.
- Rollouts happen at once, without surge or unavailable pods in between.

## See pods start

If your code cares about the way from `Pending` to `Running`, let it take a while:

```bash
cloudemu serve --k8s-progression --k8s-progression-interval 2s
```

A pod that you create yourself is now `Pending`, then `ContainerCreating`, then `Running`, one step per interval, with the events a kubelet would write. The pods of a Deployment still run at once.

CronJobs need this flag too, because only then does something look at their schedule. A schedule has the five normal fields, without `@daily` and the like.

In a Go test, turn it on with `APIServer.SetLifecycleProgression(true)` before you create the cluster, and make each step with `TickAll`. `SetClock` takes a `config.FakeClock`.

## Clusters in each cloud

| Cloud | You can manage |
|---|---|
| EKS | clusters, node groups, Fargate profiles, addons |
| AKS | clusters, agent pools, maintenance configurations, credentials |
| GKE | clusters, node pools, operations |
| ROSA | clusters, through `rosa` on the AWS port |
| ARO | clusters and credentials |

Every operation is listed in the [coverage pages](coverage/README.md). The kubeconfig leads to `https://127.0.0.1:4570/k8s/<cluster id>`. If you use CloudEmu from another machine or container, set `--advertise-host` to the name it's reached by.

With [persistence](persistence.md#kubernetes) on, clusters survive a restart and your kubeconfig stays valid. A watch that was open starts again with a fresh list.

## OpenShift

A ROSA or ARO cluster also has routes, projects, builds, image streams, templates and the other OpenShift types. `oc login`, `oc new-project`, `oc process` and `oc start-build` work.

ROSA exists only in `cloudemu serve`, not in the Go library. With the `rosa` CLI you can log in, list and delete clusters. `rosa describe cluster` fails, because it also asks for machine pools and upgrade policies.

An ARO cluster can't change its version or location after you create it, as in Azure. `listAdminCredentials` returns a working kubeconfig. The password from `listCredentials` is a placeholder.

## Resources

| Group | Kinds |
|---|---|
| core | Namespace, Pod, Service, Endpoints, ConfigMap, Secret, ServiceAccount, PersistentVolume, PersistentVolumeClaim, Node, Event, ResourceQuota, LimitRange |
| `apps` | Deployment, ReplicaSet, StatefulSet, DaemonSet |
| `batch` | Job, CronJob |
| `networking.k8s.io` | Ingress, IngressClass, NetworkPolicy |
| `rbac.authorization.k8s.io` | Role, RoleBinding, ClusterRole, ClusterRoleBinding |
| `autoscaling` | HorizontalPodAutoscaler |
| `policy` | PodDisruptionBudget |
| `storage.k8s.io` | StorageClass |
| `discovery.k8s.io` | EndpointSlice |
| `coordination.k8s.io` | Lease |
| `apiextensions.k8s.io` | CustomResourceDefinition |
| `admissionregistration.k8s.io` | MutatingWebhookConfiguration, ValidatingWebhookConfiguration |
