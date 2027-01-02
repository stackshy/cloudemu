package loadbalancer

import (
	"context"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time checks that Mock implements the GCP-specific optional interfaces.
var (
	_ driver.GCPComputeResourceStore  = (*Mock)(nil)
	_ driver.GCPBackendServicePatcher = (*Mock)(nil)
	_ driver.GCPForwardingRulePatcher = (*Mock)(nil)
)

// PutGCPResource stores an opaque GCP Compute Load Balancing resource in the
// project ctx addresses, stamped with its creation time, returning
// AlreadyExists when the (collection, scope, name) triple is already taken
// there.
//
//nolint:gocritic // hugeParam: interface method signature is fixed.
//cloudemu:operation compute
func (m *Mock) PutGCPResource(ctx context.Context, res driver.GCPResource) error {
	res.Body = cloneBody(res.Body)
	res.CreationTimestamp = m.opts.Clock.Now().UTC().Format(time.RFC3339)
	if err := m.prepareInsert(&res); err != nil {
		return err
	}

	if isInstanceGroup(res.Collection) {
		m.groupMu.Lock()
		defer m.groupMu.Unlock()

		if m.managedGroups.Has(managedGroupKey(m.project(ctx), res.Scope, res.Name)) {
			return groupExists(m.project(ctx), res.Collection, res.Scope, res.Name)
		}
	}

	key := m.resourceKey(ctx, res.Collection, res.Scope, res.Name)
	if !m.gcpResources.SetIfAbsent(key, res) {
		return cerrors.Newf(cerrors.AlreadyExists, "%s %q already exists", res.Collection, res.Name)
	}

	return nil
}

// GetGCPResource returns the stored opaque resource or NotFound.
func (m *Mock) GetGCPResource(ctx context.Context, collection, scope, name string) (*driver.GCPResource, error) {
	res, ok := m.gcpResources.Get(m.resourceKey(ctx, collection, scope, name))
	if !ok {
		if isInstanceGroup(collection) {
			if managed, found := m.managedInstanceGroup(ctx, m.project(ctx), collection, scope, name); found {
				return managed, nil
			}
		}

		return nil, cerrors.Newf(cerrors.NotFound, "%s %q not found", collection, name)
	}

	res.Body = cloneBody(res.Body)

	return &res, nil
}

// ListGCPResources returns every opaque resource in a (collection, scope)
// bucket of the project ctx addresses. An empty scope lists every scope, which
// aggregated lists use.
func (m *Mock) ListGCPResources(ctx context.Context, collection, scope string) ([]driver.GCPResource, error) {
	out := filterToSlice(m.gcpResources, func(key string, res driver.GCPResource) bool {
		project, _, _ := strings.Cut(key, keySep)

		return res.Collection == collection && (scope == "" || res.Scope == scope) && m.inProject(ctx, project)
	})

	for i := range out {
		out[i].Body = cloneBody(out[i].Body)
	}

	return append(out, m.listManagedInstanceGroups(ctx, collection, scope)...), nil
}

// DeleteGCPResource removes an opaque resource, returning NotFound when absent.
// A managed instance group and a group a backend service uses are kept.
//
//cloudemu:operation compute
func (m *Mock) DeleteGCPResource(ctx context.Context, collection, scope, name string) error {
	if isBackendGroup(collection) {
		m.groupMu.Lock()
		defer m.groupMu.Unlock()

		if err := m.checkGroupDelete(m.project(ctx), collection, scope, name); err != nil {
			return err
		}
	}

	if !m.gcpResources.Delete(m.resourceKey(ctx, collection, scope, name)) {
		return cerrors.Newf(cerrors.NotFound, "%s %q not found", collection, name)
	}

	return nil
}

// UpdateGCPResource applies mutate to a copy of the stored opaque resource,
// holding the store lock across the read-modify-write, and stores the copy only
// when it passes the collection's rules. Readers holding the old body never see
// it change. Returns NotFound when the resource does not exist.
//
//cloudemu:operation compute
func (m *Mock) UpdateGCPResource(ctx context.Context, collection, scope, name string, mutate func(*driver.GCPResource)) error {
	if err := m.checkManagedMembers(ctx, collection, scope, name, mutate); err != nil {
		return err
	}

	return m.editResource(ctx, collection, scope, name, func(res *driver.GCPResource) error {
		old, _ := res.Body[fieldFingerprint].(string)
		oldType := str(res.Body, fieldType)

		mutate(res)

		if err := checkFingerprint(res, old); err != nil {
			return err
		}

		if err := m.prepareUpdate(res); err != nil {
			return err
		}

		// Set at creation only.
		if res.Collection == collSecurityPolicies && str(res.Body, fieldType) != oldType {
			return invalidField(fieldType, str(res.Body, fieldType))
		}

		return nil
	})
}

// checkFingerprint rejects a change carrying a stale fingerprint. A URL map
// update replaces the body, so one sent without the current fingerprint is
// rejected the same way. old is kept in the
// body so that the new fingerprint is computed over the content alone.
func checkFingerprint(res *driver.GCPResource, old string) error {
	sent, _ := res.Body[fieldFingerprint].(string)

	switch {
	case old == "":
		return nil
	case sent == "" && res.Collection == collURLMaps, sent != "" && !driver.SameGCPFingerprint(sent, old):
		return driver.ErrGCPFingerprintMismatch
	}

	res.Body[fieldFingerprint] = old

	return nil
}

// editResource is the copy-on-write update every opaque resource mutation goes
// through. edit's error leaves the stored record unchanged.
func (m *Mock) editResource(ctx context.Context, collection, scope, name string,
	edit func(*driver.GCPResource) error,
) error {
	var editErr error

	updated := m.gcpResources.Update(m.resourceKey(ctx, collection, scope, name),
		func(res driver.GCPResource) driver.GCPResource {
			next := res
			next.Body = cloneBody(res.Body)

			if editErr = edit(&next); editErr != nil {
				return res
			}

			return next
		})
	if !updated {
		return cerrors.Newf(cerrors.NotFound, "%s %q not found", collection, name)
	}

	return editErr
}

// PatchGCPForwardingRule applies mutate to the forwarding rule named name (its
// driver name) under the store lock. mutate works on a copy with its own Tags
// map, so an error leaves the stored record untouched. Returns NotFound when no
// such rule exists.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPForwardingRule(ctx context.Context, name string, mutate func(*driver.LBInfo) error) error {
	arn := idgen.GCPID(m.project(ctx), "forwardingRules", name)

	var mutErr error

	updated := m.lbs.Update(arn, func(lb driver.LBInfo) driver.LBInfo {
		next := lb
		next.Tags = make(map[string]string, len(lb.Tags))

		for k, v := range lb.Tags {
			next.Tags[k] = v
		}

		if mutErr = mutate(&next); mutErr != nil {
			return lb
		}

		return next
	})
	if !updated {
		return cerrors.Newf(cerrors.NotFound, "forwarding rule %q not found", name)
	}

	return mutErr
}

// PatchGCPBackendService applies mutate to the target group named name, holding
// the store lock across the read-modify-write. mutate works on a copy with its
// own Tags map, so readers holding the stored map never see it change. Returns
// NotFound when no backend service with that name exists. New backends must name
// groups that exist.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPBackendService(ctx context.Context, name string, mutate func(*driver.TargetGroupInfo)) error {
	// CreateTargetGroup keys the store by GCPID(project, "backendServices", name),
	// so the ARN is derivable from the request project and name without scanning.
	arn := idgen.GCPID(m.project(ctx), "backendServices", name)

	m.groupMu.Lock()
	defer m.groupMu.Unlock()

	var groupErr error

	updated := m.tgs.Update(arn, func(tg driver.TargetGroupInfo) driver.TargetGroupInfo {
		next := tg
		next.Tags = make(map[string]string, len(tg.Tags))

		for k, v := range tg.Tags {
			next.Tags[k] = v
		}

		mutate(&next)

		if next.Tags[driver.GCPBackendServiceBackendsTag] != tg.Tags[driver.GCPBackendServiceBackendsTag] {
			if groupErr = m.checkBackendGroups(ctx, next.Tags); groupErr != nil {
				return tg
			}
		}

		return next
	})
	if !updated {
		return cerrors.Newf(cerrors.NotFound, "backend service %q not found", name)
	}

	return groupErr
}

// SetSubnetIPs wires the networking provider that leases in-subnet IPs, so a
// regional internal forwarding rule gets a free IP of its subnetwork and frees
// it on delete.
func (m *Mock) SetSubnetIPs(s netdriver.SubnetIPs) {
	m.subnetIPs = s
}

// ruleLease returns the subnetwork and holder of a regional INTERNAL or
// INTERNAL_MANAGED rule, or "" when the rule takes no subnet IP.
func ruleLease(tags map[string]string) (subnet, holder string) {
	scheme, region := tags[driver.GCPRuleSchemeTag], tags[driver.GCPRuleScopeTag]
	if scheme != "INTERNAL" && scheme != "INTERNAL_MANAGED" || region == "" || region == "global" {
		return "", ""
	}

	return tags[driver.GCPRuleSubnetworkTag], "projects/" + tags[driver.GCPRuleProjectTag] + "/regions/" + region +
		"/forwardingRules/" + tags[driver.GCPRuleNameTag]
}

// HoldsSubnetIP reports whether a forwarding rule leases a subnet IP as holder.
func (m *Mock) HoldsSubnetIP(holder string) bool {
	return m.lbs.Any(func(_ string, lb driver.LBInfo) bool {
		subnet, h := ruleLease(lb.Tags)

		return subnet != "" && h == holder
	})
}

// leaseRuleIP leases the IP of an internal rule in its subnetwork and returns
// it. It returns the IP the tags name for a rule that takes no subnet IP.
func (m *Mock) leaseRuleIP(ctx context.Context, tags map[string]string) (string, error) {
	subnet, holder := ruleLease(tags)
	if subnet == "" || m.subnetIPs == nil {
		return tags[driver.GCPRuleIPAddressTag], nil
	}

	ctx = scope.WithProject(ctx, tags[driver.GCPRuleProjectTag])

	return m.subnetIPs.ReserveSubnetIP(ctx, subnet, tags[driver.GCPRuleIPAddressTag], holder)
}

// releaseRuleIP frees the subnet IP an internal rule leased.
func (m *Mock) releaseRuleIP(ctx context.Context, tags map[string]string, ip string) {
	subnet, holder := ruleLease(tags)
	if subnet == "" || m.subnetIPs == nil {
		return
	}

	m.subnetIPs.ReleaseSubnetIP(scope.WithProject(ctx, tags[driver.GCPRuleProjectTag]), subnet, ip, holder)
}
