package clouddns

import (
	"context"
	"hash/fnv"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const maxResourceNameLen = 63

// validResourceName applies the name rule Cloud DNS uses for policies and
// response policies: a lowercase letter, then letters, digits or dashes, ending
// in a letter or digit.
func validResourceName(n string) bool {
	if n == "" || len(n) > maxResourceNameLen || !isLower(n[0]) || n[len(n)-1] == '-' {
		return false
	}

	for i := 0; i < len(n); i++ {
		if !isLower(n[i]) && !isDigit(n[i]) && n[i] != '-' {
			return false
		}
	}

	return true
}

func isLower(c byte) bool { return c >= 'a' && c <= 'z' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// numericID folds an opaque id into the numeric string Cloud DNS uses for
// resource ids, masked to 63 bits so it fits an int64.
func numericID(id string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))

	n := h.Sum64() & math.MaxInt64
	if n == 0 {
		n = 1
	}

	return strconv.FormatUint(n, 10)
}

// scopedKey keys a project-scoped resource.
func scopedKey(project string, parts ...string) string {
	return project + "/" + strings.Join(parts, "/")
}

// projectPrefix is the key prefix of every resource a project owns in a store.
func projectPrefix(project string) string { return project + "/" }

func validateTargets(targets []driver.ForwardingTarget) error {
	for i := range targets {
		if ip := net.ParseIP(targets[i].IPv4Address); ip == nil || ip.To4() == nil {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for 'entity.policy.alternativeNameServerConfig.targetNameServers[%d].ipv4Address': '%s'",
				i, targets[i].IPv4Address)
		}

		switch targets[i].ForwardingPath {
		case "", "default", "private":
		default:
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for 'entity.policy.alternativeNameServerConfig.targetNameServers[%d].forwardingPath': '%s'",
				i, targets[i].ForwardingPath)
		}
	}

	return nil
}

func validateNetworks(networks []string) error {
	for _, n := range networks {
		if n == "" {
			return cerrors.New(cerrors.InvalidArgument, "networkUrl must not be empty")
		}
	}

	return nil
}

func validatePolicy(p *driver.GCPPolicy) error {
	if !validResourceName(p.Name) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for 'entity.policy.name': '%s'", p.Name)
	}

	if err := validateNetworks(p.Networks); err != nil {
		return err
	}

	if p.AlternativeNameServers != nil {
		return validateTargets(p.AlternativeNameServers.TargetNameServers)
	}

	return nil
}

func clonePolicy(in *driver.GCPPolicy) *driver.GCPPolicy {
	out := *in
	out.Networks = append([]string(nil), in.Networks...)

	if in.AlternativeNameServers != nil {
		out.AlternativeNameServers = &driver.AlternativeNameServerConfig{
			TargetNameServers: append([]driver.ForwardingTarget(nil), in.AlternativeNameServers.TargetNameServers...),
			OutboundEndpoints: append([]string(nil), in.AlternativeNameServers.OutboundEndpoints...),
		}
	}

	return &out
}

// networkID reduces a network URL to its projects/{p}/global/networks/{n} form,
// so a full URL and a partial one compare equal.
func networkID(url string) string {
	if i := strings.Index(url, "projects/"); i >= 0 {
		return url[i:]
	}

	return url
}

// sharedNetwork returns the first network of want that is also in have.
func sharedNetwork(have, want []string) (string, bool) {
	for _, w := range want {
		for _, h := range have {
			if networkID(h) == networkID(w) {
				return w, true
			}
		}
	}

	return "", false
}

// checkPolicyNetworks enforces that a VPC network references at most one DNS
// server policy. The caller holds extMu.
func (m *Mock) checkPolicyNetworks(self string, networks []string) error {
	for k, p := range m.policies.All() {
		if k == self {
			continue
		}

		if n, ok := sharedNetwork(p.Networks, networks); ok {
			return cerrors.Newf(cerrors.InvalidArgument, "Network '%s' is already bound to policy '%s'.", n, p.Name)
		}
	}

	return nil
}

func policyNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "The 'parameters.policy' resource named '%s' does not exist.", name)
}

// CreatePolicy creates a Cloud DNS policy.
//
//nolint:dupl // policies and response policies are parallel resource kinds with the same shape
func (m *Mock) CreatePolicy(_ context.Context, project string, p *driver.GCPPolicy) (*driver.GCPPolicy, error) {
	if err := validatePolicy(p); err != nil {
		return nil, err
	}

	stored := clonePolicy(p)
	stored.ID = numericID(idgen.GenerateID("policy-"))
	spec := boundResource{key: scopedKey(project, p.Name), entity: "entity.policy", name: p.Name, networks: p.Networks}

	if err := insertBound(&m.extMu, m.policies, stored, spec, m.checkPolicyNetworks); err != nil {
		return nil, err
	}

	return clonePolicy(stored), nil
}

// GetPolicy returns the named policy.
func (m *Mock) GetPolicy(_ context.Context, project, name string) (*driver.GCPPolicy, error) {
	p, ok := m.policies.Get(scopedKey(project, name))
	if !ok {
		return nil, policyNotFound(name)
	}

	return clonePolicy(&p), nil
}

// ListPolicies returns the project's policies ordered by name.
func (m *Mock) ListPolicies(_ context.Context, project string) ([]driver.GCPPolicy, error) {
	out := listScoped(m.policies, projectPrefix(project), clonePolicy)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// boundResource names a resource that binds to VPC networks.
type boundResource struct {
	key, entity, name string
	networks          []string
}

// insertBound stores a new network-bound resource under mu after checking that
// its networks are free. An existing name reports AlreadyExists first.
func insertBound[V any](
	mu *sync.Mutex, s *memstore.Store[V], v *V, r boundResource, check func(self string, networks []string) error,
) error {
	mu.Lock()
	defer mu.Unlock()

	if !s.Has(r.key) {
		if err := check(r.key, r.networks); err != nil {
			return err
		}
	}

	if !s.SetIfAbsent(r.key, *v) {
		return cerrors.Newf(cerrors.AlreadyExists, "The resource '%s' named '%s' already exists", r.entity, r.name)
	}

	return nil
}

// listScoped returns clones of every value in s whose key starts with prefix.
func listScoped[V any](s *memstore.Store[V], prefix string, clone func(*V) *V) []V {
	out := []V{}

	for k, v := range s.All() {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *clone(&v))
		}
	}

	return out
}

// UpdatePolicy replaces the stored policy of the same name, keeping its id.
//
//nolint:dupl // policies and response policies are parallel resource kinds with the same shape
func (m *Mock) UpdatePolicy(_ context.Context, project string, p *driver.GCPPolicy) (*driver.GCPPolicy, error) {
	if err := validatePolicy(p); err != nil {
		return nil, err
	}

	key := scopedKey(project, p.Name)

	m.extMu.Lock()
	defer m.extMu.Unlock()

	cur, ok := m.policies.Get(key)
	if !ok {
		return nil, policyNotFound(p.Name)
	}

	if err := m.checkPolicyNetworks(key, p.Networks); err != nil {
		return nil, err
	}

	stored := clonePolicy(p)
	stored.ID = cur.ID
	m.policies.Set(key, *stored)

	return clonePolicy(stored), nil
}

// DeletePolicy deletes a policy that is no longer attached to any network.
func (m *Mock) DeletePolicy(_ context.Context, project, name string) error {
	key := scopedKey(project, name)

	m.extMu.Lock()
	defer m.extMu.Unlock()

	p, ok := m.policies.Get(key)
	if !ok {
		return policyNotFound(name)
	}

	if len(p.Networks) > 0 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Policy '%s' is still referenced by %d network(s) and cannot be deleted.", name, len(p.Networks))
	}

	m.policies.Delete(key)

	return nil
}
