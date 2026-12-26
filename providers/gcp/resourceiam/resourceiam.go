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
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// conditionalVersion is the lowest policy version that may carry conditions.
const conditionalVersion = 3

// StaleEtag is the error of a setIamPolicy whose etag no longer matches the
// stored policy. Real GCP answers it with 409 ABORTED.
func StaleEtag() error {
	return cerrors.New(cerrors.Aborted, "there were concurrent policy changes; "+
		"please retry the whole read-modify-write with the new etag")
}

// Expr is a google.type.Expr binding condition.
type Expr struct {
	Expression  string `json:"expression,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
}

// Binding grants role to members, optionally under a condition.
type Binding struct {
	Role      string   `json:"role,omitempty"`
	Members   []string `json:"members,omitempty"`
	Condition *Expr    `json:"condition,omitempty"`
}

// AuditLogConfig is one log type of an audit config.
type AuditLogConfig struct {
	LogType         string   `json:"logType,omitempty"`
	ExemptedMembers []string `json:"exemptedMembers,omitempty"`
}

// AuditConfig is the audit logging configuration for one service.
type AuditConfig struct {
	Service         string           `json:"service,omitempty"`
	AuditLogConfigs []AuditLogConfig `json:"auditLogConfigs,omitempty"`
}

// Policy is a google.iam.v1 Policy.
type Policy struct {
	Version      int           `json:"version,omitempty"`
	Bindings     []Binding     `json:"bindings,omitempty"`
	AuditConfigs []AuditConfig `json:"auditConfigs,omitempty"`
	Etag         string        `json:"etag,omitempty"`
}

// Mock holds resource policies keyed by full resource name.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	// mu makes Set's etag compare and write one atomic step.
	mu       sync.Mutex
	policies *memstore.Store[Policy]
}

// New returns an empty policy store.
func New() *Mock {
	return &Mock{policies: memstore.New[Policy]()}
}

// Get returns the policy of name, or version 1 with the initial etag when
// none was ever set.
func (m *Mock) Get(name string) Policy {
	p, ok := m.policies.Get(name)
	if !ok {
		return Policy{Version: 1, Etag: InitialEtag()}
	}

	return clonePolicy(p)
}

// Set writes p as the policy of name and returns the stored policy with its
// new etag. updateMask is the comma-separated FieldMask of the request; empty
// means "bindings,etag", so stored auditConfigs survive unless named.
func (m *Mock) Set(name string, p Policy, updateMask string) (Policy, error) {
	version := max(p.Version, 1)

	bindings, err := checkBindings(version, p.Bindings)
	if err != nil {
		return Policy{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cur, ok := m.policies.Get(name)
	curEtag := InitialEtag()

	if ok {
		curEtag = cur.Etag
	}

	if p.Etag != "" && p.Etag != curEtag {
		return Policy{}, StaleEtag()
	}

	fields := maskFields(updateMask)

	// A caller that sends the etag but an old version would drop conditions it
	// never saw (https://cloud.google.com/iam/docs/reference/rest/v1/Policy).
	// Without an etag, or when the mask leaves the bindings alone, the write is
	// allowed.
	if p.Etag != "" && version < conditionalVersion && fields["bindings"] && hasCondition(cur.Bindings) {
		return Policy{}, cerrors.New(cerrors.InvalidArgument,
			"the existing policy has conditional bindings; set policy version 3 to change it")
	}

	next := Policy{Version: version, Bindings: cur.Bindings, AuditConfigs: cur.AuditConfigs}

	if fields["bindings"] {
		next.Bindings = bindings
	}

	if fields["auditconfigs"] {
		next.AuditConfigs = p.AuditConfigs
	}

	// Kept conditional bindings still make this a version 3 policy.
	if hasCondition(next.Bindings) {
		next.Version = conditionalVersion
	}

	next.Etag = NextEtag(curEtag)
	stored := clonePolicy(next)
	m.policies.Set(name, stored)

	return clonePolicy(stored), nil
}

// Delete drops the policy of name and of every resource below it, so a
// recreated resource starts with an empty policy.
func (m *Mock) Delete(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.policies.Delete(name)

	for _, k := range m.policies.Keys() {
		if strings.HasPrefix(k, name+"/") {
			m.policies.Delete(k)
		}
	}
}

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
func checkBindings(version int, in []Binding) ([]Binding, error) {
	out := make([]Binding, 0, len(in))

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

func hasCondition(bindings []Binding) bool {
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
func clonePolicy(p Policy) Policy {
	out := Policy{Version: p.Version, Etag: p.Etag}

	for _, b := range p.Bindings {
		nb := Binding{Role: b.Role, Members: append([]string(nil), b.Members...)}

		if b.Condition != nil {
			c := *b.Condition
			nb.Condition = &c
		}

		out.Bindings = append(out.Bindings, nb)
	}

	for _, a := range p.AuditConfigs {
		na := AuditConfig{Service: a.Service}
		for _, l := range a.AuditLogConfigs {
			na.AuditLogConfigs = append(na.AuditLogConfigs,
				AuditLogConfig{LogType: l.LogType, ExemptedMembers: append([]string(nil), l.ExemptedMembers...)})
		}

		out.AuditConfigs = append(out.AuditConfigs, na)
	}

	return out
}
