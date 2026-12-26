// Package aro emulates Azure Red Hat OpenShift (ARO) —
// Microsoft.RedHatOpenShift/openShiftClusters. It mirrors the AKS mock's shape:
// each cluster registers an OpenShift-flavored ClusterState with a shared
// kubernetes.APIServer (when wired), so the kubeconfig it hands back points at a
// real in-memory OpenShift data plane that `oc` and client-go drive end-to-end.
// Without a wired data plane, the kubeconfig points at a NOT-IMPLEMENTED
// sentinel, matching the AKS Wave-1 fallback.
package aro

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// ARMProvider / ResourceType are the ARM namespace and resource the server
	// handler matches to route requests here.
	ARMProvider  = "Microsoft.RedHatOpenShift"
	ResourceType = "openShiftClusters"

	// defaultOCPVersion is the emulated OpenShift release (kube 1.29), matching
	// the data plane's identity singletons.
	defaultOCPVersion = "4.16.0"

	// aroAppsDomain is the synthetic ingress domain ARO console/API URLs hang off.
	aroAppsDomain = "aroapp.io"

	// defaultVisibility is the API server visibility of a cluster created
	// without one.
	defaultVisibility = "Public"
)

// OpenShiftCluster is a stored ARO cluster.
type OpenShiftCluster struct {
	ID                string
	Name              string
	ResourceGroup     string
	Subscription      string
	Location          string
	ProvisioningState string
	Version           string
	ConsoleURL        string
	APIServerURL      string
	// APIServerVisibility is Public or Private, set at creation.
	APIServerVisibility string
	Tags                map[string]string
	CreatedAt           time.Time
}

// ClusterInput is the create/update payload the server handler decodes from ARM.
type ClusterInput struct {
	Subscription  string
	ResourceGroup string
	Name          string
	Location      string
	Version       string
	// APIServerVisibility is Public or Private; empty means Public on create
	// and the stored value on update.
	APIServerVisibility string
	Tags                map[string]string
}

// ClusterUpdate is the PATCH payload: a nil Tags map and an empty string leave
// that field unchanged.
type ClusterUpdate struct {
	Tags                map[string]string
	Version             string
	APIServerVisibility string
}

// The ARM paths of the cluster properties an update cannot change.
const (
	versionProperty    = "properties.clusterProfile.version"
	visibilityProperty = "properties.apiserverProfile.visibility"
)

// PropertyChangeError reports an attempt to change a property that ARM does not
// let a PUT or PATCH change. The ARM handler answers it with 400
// PropertyChangeNotAllowed, the code the ARO RP uses.
type PropertyChangeError struct {
	Property string
}

func (e *PropertyChangeError) Error() string {
	return "Changing property '" + e.Property + "' is not allowed."
}

// Unwrap makes a PropertyChangeError an InvalidArgument for callers that check
// cerrors codes.
func (e *PropertyChangeError) Unwrap() error {
	return cerrors.New(cerrors.InvalidArgument, e.Error())
}

// Mock is the ARO control-plane emulator.
type Mock struct {
	mu sync.RWMutex

	// clusters key = "{subscription}/{rg}/{name}".
	clusters *memstore.Store[OpenShiftCluster]

	opts *config.Options

	// k8sAPI is the shared in-memory Kubernetes data-plane server. When set,
	// CreateOrUpdateCluster registers an OpenShift-flavored ClusterState and
	// Kubeconfig points at it; when nil, the sentinel fallback is used.
	k8sAPI *kubernetes.APIServer
	// k8sUIDs maps the cluster key → the data-plane UID registered for it.
	k8sUIDs map[string]string
}

// New creates an ARO mock.
func New(opts *config.Options) *Mock {
	kubernetes.EnsureClusterCA(opts)

	return &Mock{
		clusters: memstore.New[OpenShiftCluster](),
		opts:     opts,
		k8sUIDs:  make(map[string]string),
	}
}

// SetK8sAPI wires the shared Kubernetes data-plane server. Clusters created
// after this call back their kubeconfig with a real OpenShift data plane.
func (m *Mock) SetK8sAPI(api *kubernetes.APIServer) {
	m.mu.Lock()
	m.k8sAPI = api
	m.mu.Unlock()
}

func clusterKey(subscription, rg, name string) string {
	// ARM resource names are case-insensitive, so the key ignores case; the
	// stored cluster keeps the casing it was created with.
	return strings.ToLower(subscription + "/" + rg + "/" + name)
}

// ClusterResourceID returns the ARM resource ID for an ARO cluster.
func ClusterResourceID(subscription, rg, name string) string {
	return fmt.Sprintf("/subscriptions/%s/resourceGroups/%s/providers/%s/%s/%s",
		subscription, rg, ARMProvider, ResourceType, name)
}

func copyTags(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}

	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out
}

func (m *Mock) now() time.Time {
	if m.opts != nil && m.opts.Clock != nil {
		return m.opts.Clock.Now().UTC()
	}

	return time.Now().UTC()
}

// CreateOrUpdateCluster provisions (or updates) an ARO cluster. On first
// creation it registers an OpenShift-flavored data-plane ClusterState so the
// cluster's kubeconfig is immediately usable; the cluster comes up Succeeded.
//
//nolint:gocritic // hugeParam: input mirrors the ARM request body; value is intentional.
func (m *Mock) CreateOrUpdateCluster(_ context.Context, input ClusterInput) (*OpenShiftCluster, error) {
	if input.Name == "" {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "aro: cluster name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterKey(input.Subscription, input.ResourceGroup, input.Name)
	existing, found := m.clusters.Get(key)

	version := cmp.Or(input.Version, defaultOCPVersion)
	visibility := cmp.Or(input.APIServerVisibility, defaultVisibility)
	location := input.Location

	// Re-PUT semantics: what the request omits keeps its stored value.
	if found {
		if location != "" && !strings.EqualFold(location, existing.Location) {
			return nil, &PropertyChangeError{Property: "location"}
		}

		if err := immutableChange(&existing, input.Version, input.APIServerVisibility); err != nil {
			return nil, err
		}

		version, visibility, location = existing.Version, existing.APIServerVisibility, existing.Location
	}

	m.syncDataPlaneLocked(key, location, version)

	name, rg, sub, created := input.Name, input.ResourceGroup, input.Subscription, m.now()

	if found {
		name, rg, sub, created = existing.Name, existing.ResourceGroup, existing.Subscription, existing.CreatedAt
	}

	cluster := OpenShiftCluster{
		ID:                  ClusterResourceID(sub, rg, name),
		Name:                name,
		ResourceGroup:       rg,
		Subscription:        sub,
		Location:            location,
		ProvisioningState:   "Succeeded",
		Version:             version,
		ConsoleURL:          fmt.Sprintf("https://console-openshift-console.apps.%s.%s/", name, aroAppsDomain),
		APIServerURL:        m.apiServerURL(key, name),
		APIServerVisibility: visibility,
		Tags:                copyTags(input.Tags),
		CreatedAt:           created,
	}

	m.clusters.Set(key, cluster)

	out := cluster

	return &out, nil
}

// immutableChange refuses a version or API server visibility that differs from
// the stored one; an empty value was not sent. The ARO RP update policy rejects
// both with PropertyChangeNotAllowed, and upgrades happen inside the cluster
// (ClusterVersion spec.desiredUpdate).
func immutableChange(cluster *OpenShiftCluster, version, visibility string) error {
	if version != "" && version != cluster.Version {
		return &PropertyChangeError{Property: versionProperty}
	}

	if visibility != "" && visibility != cluster.APIServerVisibility {
		return &PropertyChangeError{Property: visibilityProperty}
	}

	return nil
}

// syncDataPlaneLocked registers the cluster's OpenShift data plane on first
// sighting (CreateOrUpdate is idempotent on the same name), reporting Azure and
// the requested version. The caller holds m.mu.
func (m *Mock) syncDataPlaneLocked(key, location, version string) {
	if m.k8sAPI == nil {
		return
	}

	if _, ok := m.k8sUIDs[key]; ok {
		return
	}

	uid, _ := m.k8sAPI.RegisterClusterWithFlavor(kubernetes.FlavorOpenShift)
	m.k8sUIDs[key] = uid

	m.k8sAPI.SetInfrastructurePlatform(uid, "Azure", location)
	m.k8sAPI.SetOpenShiftVersion(uid, version)
}

// apiServerURL is the URL `oc login` should use: the data-plane endpoint when
// one is wired (the same server the admin kubeconfig names), else a synthetic
// ARO host. The caller holds m.mu.
func (m *Mock) apiServerURL(key, name string) string {
	if m.k8sAPI != nil {
		if uid, ok := m.k8sUIDs[key]; ok {
			if base := m.k8sAPI.BaseURL(); base != "" {
				return base + "/k8s/" + uid
			}
		}
	}

	return fmt.Sprintf("https://api.%s.%s:6443/", name, aroAppsDomain)
}

// UpdateCluster applies a PATCH: tags are replaced when given. A different
// version or API server visibility is a PropertyChangeError, as in the ARO RP
// update policy; the stored value is accepted. An unknown cluster is NotFound.
func (m *Mock) UpdateCluster(_ context.Context, subscription, rg, name string, upd ClusterUpdate) (*OpenShiftCluster, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterKey(subscription, rg, name)

	cluster, ok := m.clusters.Get(key)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "aro: cluster not found: %s", name)
	}

	if err := immutableChange(&cluster, upd.Version, upd.APIServerVisibility); err != nil {
		return nil, err
	}

	if upd.Tags != nil {
		cluster.Tags = copyTags(upd.Tags)
	}

	m.clusters.Set(key, cluster)

	out := cluster

	return &out, nil
}

// GetCluster returns a cluster by resource group and name.
func (m *Mock) GetCluster(_ context.Context, subscription, rg, name string) (*OpenShiftCluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cluster, ok := m.clusters.Get(clusterKey(subscription, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "aro: cluster not found: %s", name)
	}

	out := cluster

	return &out, nil
}

// ListAllClusters lists every cluster in every subscription, in key order, for
// the cross-service inventory. Each cluster's tags are a copy.
func (m *Mock) ListAllClusters(_ context.Context) []OpenShiftCluster {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := m.clusters.SortedValues()
	for i := range out {
		out[i].Tags = copyTags(out[i].Tags)
	}

	return out
}

// ListClustersByResourceGroup lists clusters in a resource group.
func (m *Mock) ListClustersByResourceGroup(_ context.Context, subscription, rg string) []OpenShiftCluster {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []OpenShiftCluster

	for _, c := range m.clusters.SortedValues() { //nolint:gocritic // rangeValCopy: read-only filter, copy is fine.
		if strings.EqualFold(c.Subscription, subscription) && strings.EqualFold(c.ResourceGroup, rg) {
			out = append(out, c)
		}
	}

	return out
}

// ListClusters lists all clusters in a subscription.
func (m *Mock) ListClusters(_ context.Context, subscription string) []OpenShiftCluster {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []OpenShiftCluster

	for _, c := range m.clusters.SortedValues() { //nolint:gocritic // rangeValCopy: read-only filter, copy is fine.
		if strings.EqualFold(c.Subscription, subscription) {
			out = append(out, c)
		}
	}

	return out
}

// DeleteCluster removes a cluster and deregisters its data plane.
func (m *Mock) DeleteCluster(_ context.Context, subscription, rg, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := clusterKey(subscription, rg, name)

	if !m.clusters.Has(key) {
		return cerrors.Newf(cerrors.NotFound, "aro: cluster not found: %s", name)
	}

	if uid, ok := m.k8sUIDs[key]; ok && m.k8sAPI != nil {
		m.k8sAPI.DeregisterCluster(uid)
		delete(m.k8sUIDs, key)
	}

	m.clusters.Delete(key)

	return nil
}

// PurgeResourceGroup deletes every ARO cluster in the resource group and
// deregisters its data plane. It backs the ARM resource-group delete cascade.
// A cluster matches on its subscription and resource group,
// case-insensitively, so a same-named group in another subscription keeps its
// clusters.
func (m *Mock) PurgeResourceGroup(_ context.Context, subscription, resourceGroup string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, c := range m.clusters.SortedValues() { //nolint:gocritic // rangeValCopy: read-only filter, copy is fine.
		if !(scope.Scope{Subscription: c.Subscription, ResourceGroup: c.ResourceGroup}).InResourceGroup(subscription, resourceGroup) {
			continue
		}

		key := clusterKey(c.Subscription, c.ResourceGroup, c.Name)

		if uid, ok := m.k8sUIDs[key]; ok && m.k8sAPI != nil {
			m.k8sAPI.DeregisterCluster(uid)
			delete(m.k8sUIDs, key)
		}

		m.clusters.Delete(key)
	}

	return nil
}

// Kubeconfig returns the admin kubeconfig for a cluster (the ARM
// listAdminCredentials response). When a data plane is wired it points at the
// per-cluster OpenShift API under /k8s/<uid>; otherwise a NOT-IMPLEMENTED
// sentinel, mirroring AKS.
func (m *Mock) Kubeconfig(subscription, rg, name string) []byte {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.k8sAPI != nil {
		if uid, ok := m.k8sUIDs[clusterKey(subscription, rg, name)]; ok {
			if base := m.k8sAPI.BaseURL(); base != "" {
				return kubernetes.RenderKubeconfig(base, uid, name, m.k8sAPI.ClusterToken(uid), m.opts.ClusterCAData())
			}
		}
	}

	return fmt.Appendf(nil, `apiVersion: v1
kind: Config
clusters:
- name: %s
  cluster:
    server: https://ARO-DATAPLANE-NOT-IMPLEMENTED.cloudemu.local
    certificate-authority-data: %s
contexts:
- name: %s
  context:
    cluster: %s
    user: %s
current-context: %s
`, name, m.opts.ClusterCAData(), name, name, name, name)
}
