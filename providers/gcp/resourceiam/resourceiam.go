// Package resourceiam is the shared store for google.iam.v1 resource policies
// (getIamPolicy / setIamPolicy) of GCP resources that have no IAM model of
// their own. Policies are keyed by the full resource name, for example
// "projects/p/instances/i", so they are scoped per project by construction.
//
// The store follows the real IAM contract
// (https://cloud.google.com/iam/docs/policies#etag): an unset policy reads as
// version 1 with a stable initial etag, every write mints a new etag, a write
// carrying a stale etag is rejected with cerrors.Aborted, an empty etag is a blind
// overwrite, and a conditional binding needs policy version 3.
package resourceiam

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

// conditionalVersion is the lowest policy version that may carry conditions.
const conditionalVersion = 3

var _ driver.ResourceIAM = (*Mock)(nil)

// Mock holds resource policies keyed by full resource name.
type Mock struct {
	// mu makes SetIamPolicy's etag compare and write one atomic step.
	mu       sync.Mutex
	policies *memstore.Store[driver.Policy]

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty policy store.
func New() *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, policies: memstore.New[driver.Policy](counted)}
}

// GetIamPolicy returns the policy of name, or version 1 with the initial etag
// when none was ever set.
func (m *Mock) GetIamPolicy(_ context.Context, name string) (driver.Policy, error) {
	p, ok := m.policies.Get(name)
	if !ok {
		return driver.Policy{Version: 1, Etag: driver.InitialEtag()}, nil
	}

	return clonePolicy(p), nil
}

// SetIamPolicy writes p as the policy of name and returns the stored policy with
// its new etag. updateMask is the comma-separated FieldMask of the request; empty
// means "bindings,etag", so stored auditConfigs survive unless named.
func (m *Mock) SetIamPolicy(_ context.Context, name string, p driver.Policy, updateMask string) (driver.Policy, error) {
	p.Version = max(p.Version, 1)

	bindings, err := checkBindings(p.Version, p.Bindings)
	if err != nil {
		return driver.Policy{}, err
	}

	p.Bindings = bindings

	m.mu.Lock()
	defer m.mu.Unlock()

	cur, ok := m.policies.Get(name)
	curEtag := driver.InitialEtag()

	if ok {
		curEtag = cur.Etag
	}

	if p.Etag != "" && p.Etag != curEtag {
		return driver.Policy{}, driver.StaleEtag()
	}

	next, err := mergePolicy(cur, p, updateMask)
	if err != nil {
		return driver.Policy{}, err
	}

	next.Etag = driver.NextEtag(curEtag)
	stored := clonePolicy(next)
	m.policies.Set(name, stored)

	return clonePolicy(stored), nil
}

// mergePolicy returns the policy a write of p leaves in place of cur: the fields
// updateMask names come from p, the others stay.
func mergePolicy(cur, p driver.Policy, updateMask string) (driver.Policy, error) {
	fields := maskFields(updateMask)

	// A caller that sends the etag but an old version would drop conditions it
	// never saw (https://cloud.google.com/iam/docs/reference/rest/v1/Policy).
	// Without an etag, or when the mask leaves the bindings alone, the write is
	// allowed.
	if p.Etag != "" && p.Version < conditionalVersion && fields["bindings"] && hasCondition(cur.Bindings) {
		return driver.Policy{}, cerrors.New(cerrors.InvalidArgument,
			"the existing policy has conditional bindings; set policy version 3 to change it")
	}

	next := driver.Policy{Version: p.Version, Bindings: cur.Bindings, AuditConfigs: cur.AuditConfigs}

	if fields["bindings"] {
		next.Bindings = p.Bindings
	}

	if fields["auditconfigs"] {
		next.AuditConfigs = p.AuditConfigs
	}

	// Kept conditional bindings still make this a version 3 policy.
	if hasCondition(next.Bindings) {
		next.Version = conditionalVersion
	}

	return next, nil
}

// TestIamPermissions echoes back the requested permissions. CloudEmu does not
// enforce IAM, so the caller holds every permission it asks about.
func (*Mock) TestIamPermissions(_ context.Context, _ string, permissions []string) ([]string, error) {
	return slices.Clone(permissions), nil
}

// DeleteIamPolicies drops the policy of name and of every resource below it, so
// a recreated resource starts with an empty policy.
//
//cloudemu:nointercept a side effect of the intercepted resource delete; no IAM operation
func (m *Mock) DeleteIamPolicies(_ context.Context, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.policies.Delete(name)

	for _, k := range m.policies.Keys() {
		if strings.HasPrefix(k, name+"/") {
			m.policies.Delete(k)
		}
	}
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot serializes every stored policy.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	data, err := m.policies.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("resourceiam: snapshot policies: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore loads policies captured by Snapshot.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if err := m.policies.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("resourceiam: parse snapshot: %w", err)
	}

	return nil
}

// checkBindings rejects a conditional binding below version 3 and drops
// bindings with no members, which real IAM does not store.
func checkBindings(version int, in []driver.Binding) ([]driver.Binding, error) {
	out := make([]driver.Binding, 0, len(in))

	for _, b := range in {
		if b.Condition != nil && version < conditionalVersion {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"policy version %d cannot contain the conditional binding for role %s; use version 3", version, b.Role)
		}

		if err := CheckMembers(b.Members); err != nil {
			return nil, err
		}

		if len(b.Members) > 0 {
			out = append(out, b)
		}
	}

	return out, nil
}

func hasCondition(bindings []driver.Binding) bool {
	for _, b := range bindings {
		if b.Condition != nil {
			return true
		}
	}

	return false
}

// maskFields returns the lowercased, underscore-free field names of mask, or
// the IAM default "bindings,etag" when mask is empty.
func maskFields(mask string) map[string]bool {
	if strings.TrimSpace(mask) == "" {
		mask = "bindings,etag"
	}

	out := map[string]bool{}

	for _, f := range strings.Split(mask, ",") {
		f = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(f), "_", ""))
		out[strings.TrimPrefix(f, "policy.")] = true
	}

	return out
}

// clonePolicy deep-copies p so callers never share slices with the store.
func clonePolicy(p driver.Policy) driver.Policy {
	out := driver.Policy{Version: p.Version, Etag: p.Etag}

	for _, b := range p.Bindings {
		nb := driver.Binding{Role: b.Role, Members: append([]string(nil), b.Members...)}

		if b.Condition != nil {
			c := *b.Condition
			nb.Condition = &c
		}

		out.Bindings = append(out.Bindings, nb)
	}

	for _, a := range p.AuditConfigs {
		na := driver.AuditConfig{Service: a.Service}
		for _, l := range a.AuditLogConfigs {
			na.AuditLogConfigs = append(na.AuditLogConfigs,
				driver.AuditLogConfig{LogType: l.LogType, ExemptedMembers: append([]string(nil), l.ExemptedMembers...)})
		}

		out.AuditConfigs = append(out.AuditConfigs, na)
	}

	return out
}
