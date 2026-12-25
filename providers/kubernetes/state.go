package kubernetes

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/version"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// ClusterState is the in-memory backing store for one Kubernetes cluster's
// data plane. Every cluster registered with an APIServer gets its own
// ClusterState: two EKS clusters in the same test never see each other's
// resources.
//
// Resources are kept in plain Go maps under a single RWMutex. The K8s API
// is read-heavy in the typical test scenario (Reflector list + watch), and
// the surface is small enough that finer-grained locking would just add
// complexity without measurable gain.
type ClusterState struct {
	mu sync.RWMutex

	// rv is the cluster-wide monotonic resourceVersion counter. Every mutating
	// write (create/update/patch/delete, across the typed maps AND the registry
	// stores) sources its object resourceVersion from nextClusterRVLocked at
	// write time, and every list stamps its list-level resourceVersion from the
	// current value, so a list's resourceVersion is always >= every item's, the
	// invariant client-go reflectors rely on to start a watch. It is a plain
	// value field guarded by mu (snapshot-friendly for #868).
	rv uint64

	// watchFloor is the resourceVersion the watch history starts at: 0 for a
	// fresh cluster (so a watch from a bootstrap object's own RV is valid), or
	// the restored RV after a snapshot restore. A watch resuming from an RV
	// below it gets a 410 Expired ERROR event, the "too old resource version"
	// signal client-go reflectors relist on.
	watchFloor uint64

	// clock sources every timestamp the data plane stamps (creationTimestamp,
	// pod start/condition times). A FakeClock makes all of them deterministic;
	// defaults to config.RealClock.
	clock config.Clock

	// lifecycleProgression, when true, makes directly-created Pods start Pending
	// and advance Pending->ContainerCreating->Running only as Tick() is called
	// (KWOK-style staged lifecycle on a logical clock). Default false keeps the
	// synchronous instant-Running behavior every existing test relies on. Set
	// once at registration (see APIServer.SetLifecycleProgression).
	lifecycleProgression bool

	// nodeCount is how many synthetic Nodes this cluster seeds at creation
	// (default 1). It is fixed for the cluster's lifetime; node membership is
	// immutable. N>1 opts into the multi-node first-fit scheduler; N=1 keeps the
	// single-node instant-schedule behavior. Set once at registration (see
	// APIServer.SetNodeCount).
	nodeCount int

	// serverVersion is what /version reports. The EKS, AKS and GKE providers
	// set it from the cluster's control-plane version (SetClusterVersion); a
	// cluster with no cloud parent keeps defaultServerVersion.
	serverVersion version.Info
	// pendingVersion, when set, replaces serverVersion once its time comes
	// (see SetClusterVersionAt).
	pendingVersion *pendingServerVersion

	// managedNodes turns true the first time a managed node pool (SyncNodePool)
	// adds a Node. The bootstrap nodes are retired at that point and scheduling
	// becomes strict: the single-node place-anywhere shortcut no longer applies,
	// so a Pod no node accepts stays Pending, even with zero nodes.
	managedNodes bool

	// nextNodeOrdinal is the launch ordinal (and IP) allocator for managed pool
	// Nodes, so a node launched after a scale down never reuses an address.
	nextNodeOrdinal uint32

	// namespaces is cluster-scoped, keyed by namespace name.
	namespaces map[string]*corev1.Namespace

	// configMaps is namespaced, keyed by "<namespace>/<name>".
	configMaps map[string]*corev1.ConfigMap

	// pods is namespaced, keyed by "<namespace>/<name>".
	pods map[string]*corev1.Pod

	// secrets is namespaced, keyed by "<namespace>/<name>".
	secrets map[string]*corev1.Secret

	// serviceAccounts is namespaced, keyed by "<namespace>/<name>".
	serviceAccounts map[string]*corev1.ServiceAccount

	// services is namespaced, keyed by "<namespace>/<name>".
	services map[string]*corev1.Service

	// deployments lives under apps/v1, keyed by "<namespace>/<name>".
	deployments map[string]*appsv1.Deployment
	// pdbs lives under policy/v1, keyed by "<namespace>/<name>".
	pdbs map[string]*policyv1.PodDisruptionBudget

	// endpoints is keyed by "<namespace>/<name>". Real apiserver populates
	// Subsets[].Addresses from Pods that match the Service selector via the
	// endpoints controller. Wave 2 doesn't ship a controller, so endpoints
	// objects are auto-created (empty) when their backing Service is created
	// and torn down when it's deleted.
	endpoints map[string]*corev1.Endpoints

	// nextClusterIP is the monotonic counter used to hand out Service
	// ClusterIPs from 10.96.0.0/12. Incremented under mu.Lock by
	// allocateClusterIP. Real apiserver uses an in-memory bitmap; the
	// monotonic counter is enough for tests.
	nextClusterIP uint32

	// nextPodIP is the monotonic counter for synthetic Pod IPs out of
	// 10.244.0.0/16 (the kubeadm/Flannel default pod CIDR), handed out by the
	// reconciler when it brings a controller's Pods up Running.
	nextPodIP uint32

	// reg is the generic resource registry backing the kinds that don't have a
	// hand-written handler (ReplicaSet, StatefulSet, DaemonSet, …).
	reg *registry

	// eventIndex deduplicates emitted Events: it maps an aggregation key
	// (involvedObject + reason + message + type) to the "<ns>/<name>" store key of
	// the Event carrying that aggregation, so a repeated event increments count +
	// lastTimestamp instead of spamming the store (real k8s aggregates the same
	// way). The Event objects themselves live in the registry Event store like
	// every other kind; this is only the find-and-increment index. Plain
	// string->string map so it snapshots cleanly for #868.
	eventIndex map[string]string

	// taintEvictions holds, per bound Pod UID, the cluster-clock time its
	// NoExecute toleration expires (tolerationSeconds), the stand-in for the
	// taint-eviction controller's in-memory timers. Entries drop when the taint
	// is removed, the Pod leaves the node, or the Pod is evicted. Not persisted:
	// after a restore the timers restart.
	taintEvictions map[types.UID]time.Time

	// While holdNodes is set by a scheduling sweep, heldNodes keeps the parsed
	// node set.
	holdNodes bool
	heldNodes []schedNode

	// admissionEnabled and admissionClient configure the opt-in admission
	// webhook chain (see APIServer.SetAdmissionEnabled and admission.go).
	// Set once at registration; admissionClient is never nil.
	admissionEnabled bool
	admissionClient  *http.Client

	// graceMayPend and foregroundMayPend are set when a deletion starts waiting
	// on time or on dependents, so settle scans only while one may be waiting.
	graceMayPend      atomic.Bool
	foregroundMayPend atomic.Bool
	// gc is the ownership graph the garbage collector works from.
	gc *gcIndex

	// flavor selects the served API surface. FlavorOpenShift additionally
	// registers the *.openshift.io groups and seeds the OpenShift identity
	// singletons; FlavorKubernetes (the default) serves only upstream groups.
	flavor Flavor

	// oauthTokens maps a minted OAuth access token to the username it was
	// issued for, so `oc whoami` (GET users/~) can resolve the caller. Only
	// written by the OpenShift OAuth server (openshift_oauth.go). Guarded by mu.
	oauthTokens map[string]string

	// token is the bearer token the cluster's kubeconfigs carry, minted at
	// registration. distribution and name are the managed control plane that
	// created the cluster and its name there (SetClusterOwner). All three pick
	// how the authenticate stage treats a request. Guarded by mu.
	token        string
	distribution Distribution
	name         string

	// Per-resource Watch broadcasters. Handlers publish on Create/Update/
	// Patch/Delete; ?watch=true requests subscribe via streamWatch.
	wNamespaces      *broadcaster
	wConfigMaps      *broadcaster
	wPods            *broadcaster
	wSecrets         *broadcaster
	wServiceAccounts *broadcaster
	wServices        *broadcaster
	wDeployments     *broadcaster
	wEndpoints       *broadcaster
}

// firstClusterIPOffset is the first integer offset above 10.96.0.0 that the
// service ClusterIP allocator hands out (so the first allocated IP is
// 10.96.0.1). 10.96.0.0/12 is the kubeadm default service CIDR; we keep
// the same convention so allocations look familiar in tests.
const firstClusterIPOffset uint32 = 1

// newClusterState returns state pre-populated with the three implicit
// namespaces (default, kube-system, kube-public) and a "default"
// ServiceAccount in each, matching the bootstrap state of a fresh real
// cluster.
func newClusterState(
	clock config.Clock, admissionEnabled bool, admissionClient *http.Client, lifecycleProgression bool, nodeCount int,
	flavor Flavor,
) *ClusterState {
	if clock == nil {
		clock = config.RealClock{}
	}

	if admissionClient == nil {
		admissionClient = &http.Client{Timeout: defaultAdmissionTimeout}
	}

	if nodeCount < 1 {
		nodeCount = 1
	}

	// OpenShift is a superset: it serves the upstream groups plus the
	// *.openshift.io groups. Kubernetes clusters get only the upstream set.
	defs := registeredResources()
	if flavor == FlavorOpenShift {
		defs = concat(defs, openshiftRegistryDefs())
	}

	s := &ClusterState{
		clock:                clock,
		flavor:               flavor,
		lifecycleProgression: lifecycleProgression,
		nodeCount:            nodeCount,
		serverVersion:        DefaultServerVersion(),
		namespaces:           make(map[string]*corev1.Namespace),
		configMaps:           make(map[string]*corev1.ConfigMap),
		pods:                 make(map[string]*corev1.Pod),
		secrets:              make(map[string]*corev1.Secret),
		serviceAccounts:      make(map[string]*corev1.ServiceAccount),
		services:             make(map[string]*corev1.Service),
		deployments:          make(map[string]*appsv1.Deployment),
		pdbs:                 make(map[string]*policyv1.PodDisruptionBudget),
		endpoints:            make(map[string]*corev1.Endpoints),
		eventIndex:           make(map[string]string),
		taintEvictions:       make(map[types.UID]time.Time),
		nextClusterIP:        firstClusterIPOffset,
		nextPodIP:            1,
		reg:                  newRegistry(defs),
		admissionEnabled:     admissionEnabled,
		admissionClient:      admissionClient,
		oauthTokens:          make(map[string]string),
		token:                newClusterToken(),
		distribution:         DistributionUpstream,
		wNamespaces:          newBroadcaster(),
		wConfigMaps:          newBroadcaster(),
		wPods:                newBroadcaster(),
		wSecrets:             newBroadcaster(),
		wServiceAccounts:     newBroadcaster(),
		wServices:            newBroadcaster(),
		wDeployments:         newBroadcaster(),
		wEndpoints:           newBroadcaster(),
	}

	s.watchOwnership()

	for _, name := range []string{"default", "kube-system", "kube-public", "kube-node-lease"} {
		s.namespaces[name] = s.newNamespaceObject(name)
		// Real apiserver auto-creates a "default" ServiceAccount in every
		// namespace. We do the same so `kubectl get sa default` works in
		// the bootstrap namespaces.
		sa := s.newServiceAccountObject(name, "default")
		s.serviceAccounts[serviceAccountKey(name, "default")] = sa
	}

	// Bootstrap the synthetic Node(s) reconciler-materialized Pods schedule onto.
	// Node 0 (cloudemu-node-0) is the control-plane; with --k8s-nodes>1 it is
	// tainted NoSchedule and cloudemu-node-1.. are workers. Without a Node object
	// `kubectl get nodes` is empty and Pods/DaemonSets reference a missing node.
	if store := s.reg.getStore("", "v1", "nodes"); store != nil {
		tainted := s.nodeCount > 1

		for i := range s.nodeCount {
			node := s.newNodeObject(i, tainted)
			s.stampRegistryRVLocked(node)
			store.items[objKey("", node.GetName())] = node

			s.seedNodeLeaseLocked(node.GetName())
		}
	}

	// Seed the standard kube-system add-ons (coredns, kube-dns Service,
	// kube-proxy DaemonSet) so a fresh cluster looks managed, not empty.
	s.seedKubeSystemLocked()

	// OpenShift-flavored clusters boot with the identity singletons a real
	// cluster always has (ClusterVersion "version", Infrastructure "cluster").
	if flavor == FlavorOpenShift {
		s.seedOpenShiftSingletonsLocked()
		s.backfillProjectsLocked()
	}

	return s
}

// watchOwnership feeds the garbage collector's index from the broadcasters.
func (s *ClusterState) watchOwnership() {
	s.gc = newGCIndex()

	for kind, b := range map[string]*broadcaster{
		kindNamespace: s.wNamespaces, kindConfigMap: s.wConfigMaps, kindPod: s.wPods, kindSecret: s.wSecrets,
		kindServiceAccount: s.wServiceAccounts, kindService: s.wServices, kindEndpoints: s.wEndpoints,
	} {
		b.observe = s.gc.hook(schema.GroupKind{Kind: kind})
	}

	s.wDeployments.observe = s.gc.hook(schema.GroupKind{Group: apiGroupApps, Kind: hpaTargetKindDeployment})
	s.reg.setObserver(s.gc.hook(schema.GroupKind{}))
}

// now returns the current time from the cluster's clock as a metav1.Time. Every
// data-plane timestamp flows through here so a FakeClock renders them all
// deterministic for tests.
func (s *ClusterState) now() metav1.Time {
	return metav1.NewTime(s.clock.Now())
}

// nextClusterRVLocked advances the cluster-wide resourceVersion counter and
// returns the new value as a string. Every mutating write stamps its object's
// resourceVersion from this at write time. Callers hold s.mu (write lock).
func (s *ClusterState) nextClusterRVLocked() string {
	s.rv++

	return strconv.FormatUint(s.rv, 10)
}

// peekClusterRVLocked returns what the next resourceVersion WOULD be without
// advancing the counter. Used only by the dry-run echo paths, which must have
// zero side effects. Callers hold s.mu.
func (s *ClusterState) peekClusterRVLocked() string {
	return strconv.FormatUint(s.rv+1, 10)
}

// rvForRequestLocked returns the resourceVersion a typed create/update/patch
// should stamp on its object. A real write advances the cluster counter; a
// server dry-run must be side-effect-free, so it peeks the would-be value
// without consuming it. Callers hold s.mu.
func (s *ClusterState) rvForRequestLocked(r *http.Request) string {
	if isDryRun(r) {
		return s.peekClusterRVLocked()
	}

	return s.nextClusterRVLocked()
}

// clusterRVLocked returns the current cluster resourceVersion (the highest one
// handed out so far), stamped as the list-level resourceVersion of every list
// response. It is >= every item's resourceVersion. Callers hold s.mu.
func (s *ClusterState) clusterRVLocked() string {
	return strconv.FormatUint(s.rv, 10)
}

// stampRegistryRVLocked stamps a fresh cluster resourceVersion onto a
// registry-backed (unstructured) object. It replaces the old per-store counter
// so registry kinds share the same monotonic sequence as the typed kinds.
// Callers hold s.mu.
func (s *ClusterState) stampRegistryRVLocked(obj *unstructured.Unstructured) {
	obj.SetResourceVersion(s.nextClusterRVLocked())
}

// ServeHTTP dispatches a Kubernetes REST request into the per-resource
// handlers. The request's URL has already been stripped of the /k8s/<uid>
// prefix by server/kubernetes, so r.URL.Path here starts with /api/v1/...
// or /apis/<group>/<version>/...
func (s *ClusterState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A scheduled version switch that has come due applies before the request
	// reads, so the seeded nodes report the new version too.
	s.settleVersion()

	if serveHealth(w, r) {
		return
	}

	// OpenShift-only pseudo-endpoints (whoami, project requests, build
	// instantiate, processed templates, authorization reviews) have no registry
	// store or Route shape, so they are intercepted before discovery/routing.
	if s.serveOpenShiftIntercept(w, r) {
		return
	}

	if !validWriteDryRun(w, r) {
		return
	}

	// Deletions whose grace period ran out, or whose dependents are now gone,
	// complete before the request reads or after it writes.
	s.settle()

	if r.Method != http.MethodGet {
		defer s.settle()
	}

	// Discovery first: /api, /apis and the group-version lists are not
	// resource paths and parseRoute cannot represent them.
	if s.serveDiscovery(w, r) {
		return
	}

	// metrics.k8s.io is an aggregated API, not a registry-backed kind: it has
	// no persisted objects, so it can't go through parseRoute/serveRegistry.
	if strings.HasPrefix(r.URL.Path, metricsAPIPrefix) {
		s.serveMetrics(w, r)

		return
	}

	// SubjectAccessReview is a POST-only, non-persisted "review" API: it has
	// no registry store and no Route shape (parseRoute assumes a resource
	// collection/item), so it's dispatched here before route parsing.
	if r.Method == http.MethodPost && r.URL.Path == pathSubjectAccessReviews {
		s.serveSubjectAccessReview(w, r)

		return
	}

	route := parseRoute(r.URL.Path)
	if route == nil {
		k8sstatus.WriteNotFound(w, "k8s api: unrecognized path "+r.URL.Path)

		return
	}

	if r.Method == http.MethodDelete || route.Subresource == subresourceEviction {
		var ok bool
		if r, ok = withDeleteOptions(w, r, route); !ok {
			return
		}
	}

	// Subresources (/status, /scale, …) are handled separately so the object
	// handlers below never mis-parse them as a write against the parent.
	// Registry-backed kinds serve their own subresources; typed kinds go
	// through serveSubresource.
	if route.Subresource != "" {
		if st := s.reg.lookup(route); st != nil {
			s.serveRegistry(w, r, route, st)

			return
		}

		s.serveSubresource(w, r, route)

		return
	}

	s.dispatchResource(w, r, route)
}

// dispatchResource routes an object (non-subresource) request to the typed
// handler for its resource, falling back to the registry for registry-backed
// kinds.
//
//nolint:gocyclo // flat per-resource dispatch switch; one arm per typed kind.
func (s *ClusterState) dispatchResource(w http.ResponseWriter, r *http.Request, route *Route) {
	if s.isDeleteCollection(r, route) {
		s.deleteCollection(w, r, route)

		return
	}

	switch route.Resource {
	case "namespaces":
		s.serveNamespaces(w, r, route)
	case "configmaps":
		s.serveConfigMaps(w, r, route)
	case resourcePods:
		s.servePods(w, r, route)
	case "secrets":
		s.serveSecrets(w, r, route)
	case "serviceaccounts":
		s.serveServiceAccounts(w, r, route)
	case "services":
		s.serveServices(w, r, route)
	case resourceDeployments:
		s.serveDeployments(w, r, route)
	case "poddisruptionbudgets":
		s.servePDBs(w, r, route)
	case "endpoints":
		s.serveEndpoints(w, r, route)
	default:
		if st := s.reg.lookup(route); st != nil {
			s.serveRegistry(w, r, route, st)

			return
		}

		k8sstatus.WriteNotFound(w, "k8s api: resource not implemented: "+route.Resource)
	}
}
