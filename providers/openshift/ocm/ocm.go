// Package ocm emulates the Red Hat OpenShift Cluster Manager (OCM) cluster
// management surface that the `rosa` CLI drives — api.openshift.com's
// /api/clusters_mgmt/v1/clusters. Each created cluster registers an
// OpenShift-flavored ClusterState with a shared kubernetes.APIServer (when
// wired), so the api.url OCM reports points at a real in-memory OpenShift data
// plane that `oc` operates against.
//
// ROSA on a real cluster is a heavy, asynchronous provision (AWS roles, OIDC,
// installer); the emulator converges instantly — a created cluster is `ready`
// immediately — because its value is exercising the OCM API contract and the
// resulting data plane, not simulating install time.
package ocm

import (
	"context"
	"maps"
	"regexp"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// defaultOCPVersion is the emulated OpenShift release (kube 1.29), matching the
// data plane's identity singletons.
const (
	defaultOCPVersion = "4.16.0"
	cloudAWS          = "aws"
)

// tokenLifetime is how long a minted SSO access token claims to be valid.
const tokenLifetime = 900 * time.Second

// AccessToken is an SSO access token minted for `rosa login`.
type AccessToken struct {
	ID        string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// Cluster is a stored OCM/ROSA cluster.
type Cluster struct {
	ID            string
	Name          string
	State         string
	CloudProvider string
	Region        string
	Version       string
	APIURL        string
	ConsoleURL    string
	Product       string
	CreatedAt     time.Time
	// Properties are the free-form cluster properties the create body carries;
	// rosa stores the creator ARN here (rosa_creator_arn) and filters on it.
	Properties map[string]string `json:",omitempty"`
	// STSRoleARN and STSSupportRoleARN are aws.sts.role_arn and
	// aws.sts.support_role_arn from the create body (empty for a non-STS cluster).
	STSRoleARN        string `json:",omitempty"`
	STSSupportRoleARN string `json:",omitempty"`
}

// ClusterInput is the create payload decoded from the OCM cluster body.
type ClusterInput struct {
	Name          string
	CloudProvider string
	Region        string
	Version       string
	Product       string
	Properties    map[string]string
	// STSRoleARN and STSSupportRoleARN come from aws.sts in the create body.
	STSRoleARN        string
	STSSupportRoleARN string
}

// Mock is the OCM cluster-management emulator.
type Mock struct {
	mu sync.RWMutex

	clusters *memstore.Store[Cluster]

	opts *config.Options

	k8sAPI  *kubernetes.APIServer
	k8sUIDs map[string]string // cluster ID -> data-plane UID
}

// New creates an OCM mock.
func New(opts *config.Options) *Mock {
	kubernetes.EnsureClusterCA(opts)

	return &Mock{
		clusters: memstore.New[Cluster](),
		opts:     opts,
		k8sUIDs:  make(map[string]string),
	}
}

// SetK8sAPI wires the shared Kubernetes data-plane server.
func (m *Mock) SetK8sAPI(api *kubernetes.APIServer) {
	m.mu.Lock()
	m.k8sAPI = api
	m.mu.Unlock()
}

func (m *Mock) now() time.Time {
	if m.opts != nil && m.opts.Clock != nil {
		return m.opts.Clock.Now().UTC()
	}

	return time.Now().UTC()
}

// MintToken returns a new SSO access token, issued now by the provider clock.
// The emulator accepts any credentials, so minting never fails.
func (m *Mock) MintToken() AccessToken {
	now := m.now()

	return AccessToken{ID: "cloudemu-ocm-" + idgen.GenerateID(""), IssuedAt: now, ExpiresAt: now.Add(tokenLifetime)}
}

// clusterNameRE is the ROSA cluster name rule: a lowercase DNS label of at most
// 54 characters that starts with a letter. The name becomes part of the cluster's
// DNS names (api.<name>...).
var clusterNameRE = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,52}[a-z0-9])?$`)

// validateClusterName checks a cluster name against the ROSA rule.
func validateClusterName(name string) error {
	if name == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "ocm: cluster name is required")
	}

	if !clusterNameRE.MatchString(name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"ocm: cluster name %q is not valid: it must consist of no more than 54 lowercase alphanumeric "+
				"characters or '-', start with a letter, and end with an alphanumeric character", name)
	}

	return nil
}

// CreateCluster provisions an OCM cluster. It registers an OpenShift-flavored
// data plane and reports the cluster `ready` with an api.url pointing at it.
//
//nolint:gocritic // hugeParam: input mirrors the OCM request body; value is intentional.
func (m *Mock) CreateCluster(_ context.Context, input ClusterInput) (*Cluster, error) {
	if err := validateClusterName(input.Name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// OCM cluster names are unique; a duplicate would also make a lookup by name
	// (what `rosa` does for every command) ambiguous.
	for _, existing := range m.clusters.SortedValues() {
		if existing.Name == input.Name {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "ocm: cluster name %q is already in use", input.Name)
		}
	}

	id := idgen.GenerateID("")

	version := input.Version
	if version == "" {
		version = defaultOCPVersion
	}

	product := input.Product
	if product == "" {
		product = "rosa"
	}

	cloud := input.CloudProvider
	if cloud == "" {
		cloud = cloudAWS
	}

	apiURL := "https://api." + input.Name + ".cloudemu.openshiftapps.com:6443"

	if m.k8sAPI != nil {
		uid, _ := m.k8sAPI.RegisterClusterWithFlavor(kubernetes.FlavorOpenShift)
		m.k8sUIDs[id] = uid

		if cloud == cloudAWS {
			m.k8sAPI.SetInfrastructurePlatform(uid, "AWS", input.Region)
		}

		m.k8sAPI.SetOpenShiftVersion(uid, version)

		if base := m.k8sAPI.BaseURL(); base != "" {
			apiURL = base + "/k8s/" + uid
		}
	}

	cluster := Cluster{
		ID:            id,
		Name:          input.Name,
		State:         "ready",
		CloudProvider: cloud,
		Region:        input.Region,
		Version:       version,
		APIURL:        apiURL,
		ConsoleURL:    "https://console-openshift-console.apps." + input.Name + ".cloudemu.openshiftapps.com",
		Product:       product,
		CreatedAt:     m.now(),
		Properties:    maps.Clone(input.Properties),

		STSRoleARN:        input.STSRoleARN,
		STSSupportRoleARN: input.STSSupportRoleARN,
	}

	m.clusters.Set(id, cluster)

	out := cloneCluster(cluster)

	return &out, nil
}

// GetCluster returns a cluster by ID.
func (m *Mock) GetCluster(_ context.Context, id string) (*Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "ocm: cluster not found: %s", id)
	}

	out := cloneCluster(cluster)

	return &out, nil
}

// ListClusters returns all clusters sorted by ID.
func (m *Mock) ListClusters(_ context.Context) []Cluster {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.clusters.SortedValues()
	for i := range all {
		all[i] = cloneCluster(all[i])
	}

	return all
}

// cloneCluster copies c with its own Properties map, so a caller cannot change
// the stored cluster through a returned value.
func cloneCluster(c Cluster) Cluster { //nolint:gocritic // hugeParam: value copy is the point.
	c.Properties = maps.Clone(c.Properties)

	return c
}

// DeleteCluster tears down a cluster and its data plane. The emulator removes
// the cluster at once (real OCM passes through an "uninstalling" state first);
// OCM returns 204.
func (m *Mock) DeleteCluster(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.clusters.Has(id) {
		return cerrors.Newf(cerrors.NotFound, "ocm: cluster not found: %s", id)
	}

	if uid, ok := m.k8sUIDs[id]; ok && m.k8sAPI != nil {
		m.k8sAPI.DeregisterCluster(uid)
		delete(m.k8sUIDs, id)
	}

	m.clusters.Delete(id)

	return nil
}

// Kubeconfig returns the admin kubeconfig for a cluster (the OCM
// clusters/{id}/credentials response), pointing at the OpenShift data plane when
// wired.
func (m *Mock) Kubeconfig(id string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "ocm: cluster not found: %s", id)
	}

	if m.k8sAPI != nil {
		if uid, wired := m.k8sUIDs[id]; wired {
			if base := m.k8sAPI.BaseURL(); base != "" {
				return kubernetes.RenderKubeconfig(base, uid, cluster.Name, m.k8sAPI.ClusterToken(uid), m.opts.ClusterCAData()), nil
			}
		}
	}

	return nil, cerrors.Newf(cerrors.FailedPrecondition, "ocm: no data plane wired for cluster %s", id)
}
