package identity

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// dynamicGroupLabel is how a dynamic group names itself in error messages.
const dynamicGroupLabel = "dynamic group"

// DynamicGroupSpec describes a dynamic group to create. A dynamic group grants
// an identity to compute instances, functions and other resources whose
// attributes satisfy its matching rule, rather than to users added one by one.
type DynamicGroupSpec struct {
	CompartmentID string
	Name          string
	Description   string
	MatchingRule  string
	FreeformTags  map[string]string
}

// DynamicGroupUpdate carries the mutable fields of a dynamic group. A nil
// field leaves the stored value alone, so a description can be cleared with a
// pointer to "". The matching rule can be replaced but never emptied. OCI does
// not rename a dynamic group.
type DynamicGroupUpdate struct {
	Description  *string
	MatchingRule *string
	FreeformTags map[string]string
}

// DynamicGroupInfo describes a dynamic group. CloudEmu stores the matching rule
// as given and never evaluates it against any resource.
type DynamicGroupInfo struct {
	ID             string
	CompartmentID  string
	Name           string
	Description    string
	MatchingRule   string
	TimeCreated    string
	LifecycleState string
	FreeformTags   map[string]string
}

// CreateOCIDynamicGroup creates a compartment-scoped dynamic group. Its name
// shares the namespace of the portable driver's roles, which are dynamic
// groups too, and of user groups, as OCI requires; it is unique regardless of
// case.
func (m *Mock) CreateOCIDynamicGroup(_ context.Context, spec DynamicGroupSpec) (*DynamicGroupInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkDynamicGroupName(spec.Name); err != nil {
		return nil, err
	}

	if strings.TrimSpace(spec.MatchingRule) == "" {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "dynamic group %q needs a matching rule", spec.Name)
	}

	dg := &dynamicGroup{
		ID:           idgen.GlobalOCID(kindDynamicGroup, m.opts.Realm),
		Name:         spec.Name,
		Description:  spec.Description,
		MatchingRule: spec.MatchingRule,
		TimeCreated:  m.now(),
		Scope:        scope.Scope{Compartment: m.compartmentOr(spec.CompartmentID)},
		FreeformTags: copyTags(spec.FreeformTags),
	}
	m.dynamicGroups.Set(dg.ID, dg)

	return toDynamicGroupInfo(dg), nil
}

// GetOCIDynamicGroup returns the dynamic group with the given OCID.
func (m *Mock) GetOCIDynamicGroup(_ context.Context, id string) (*DynamicGroupInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	dg, ok := m.dynamicGroups.Get(id)
	if !ok {
		return nil, dynamicGroupNotFound(id)
	}

	return toDynamicGroupInfo(dg), nil
}

// ListOCIDynamicGroups returns the dynamic groups in one compartment.
func (m *Mock) ListOCIDynamicGroups(_ context.Context, compartmentID string) ([]DynamicGroupInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	filter := scope.Scope{Compartment: compartmentID}
	all := m.dynamicGroups.SortedValues()
	out := make([]DynamicGroupInfo, 0, len(all))

	for _, dg := range all {
		if dg.Scope.Matches(filter) {
			out = append(out, *toDynamicGroupInfo(dg))
		}
	}

	return out, nil
}

// UpdateOCIDynamicGroup applies the mutable fields of a dynamic group.
func (m *Mock) UpdateOCIDynamicGroup(
	_ context.Context, id string, upd DynamicGroupUpdate,
) (*DynamicGroupInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out *DynamicGroupInfo

	found, err := m.dynamicGroups.Mutate(id, func(p **dynamicGroup) error {
		dg := *p

		if upd.MatchingRule != nil && strings.TrimSpace(*upd.MatchingRule) == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "dynamic group %q needs a matching rule", dg.Name)
		}

		if upd.Description != nil {
			dg.Description = *upd.Description
		}

		if upd.MatchingRule != nil {
			dg.MatchingRule = *upd.MatchingRule
		}

		if upd.FreeformTags != nil {
			dg.FreeformTags = copyTags(upd.FreeformTags)
		}

		out = toDynamicGroupInfo(dg)

		return nil
	})
	if !found {
		return nil, dynamicGroupNotFound(id)
	}

	return out, err
}

// DeleteOCIDynamicGroup deletes the dynamic group with the given OCID.
func (m *Mock) DeleteOCIDynamicGroup(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.dynamicGroups.Delete(id) {
		return dynamicGroupNotFound(id)
	}

	return nil
}

// checkDynamicGroupName validates a new dynamic group name and refuses one a
// dynamic group or a user group already holds: OCI makes a group name unique
// across both kinds. Callers hold m.mu.
func (m *Mock) checkDynamicGroupName(name string) error {
	if err := validateName(dynamicGroupLabel, name); err != nil {
		return err
	}

	if _, found := m.dynamicGroupNamed(name); found {
		return cerrors.Newf(cerrors.AlreadyExists, "dynamic group %q already exists", name)
	}

	if _, found := findByName(m.groups, name); found {
		return cerrors.Newf(cerrors.AlreadyExists, "a group named %q already exists", name)
	}

	return nil
}

// dynamicGroupNotFound reports a dynamic group OCID that names nothing.
func dynamicGroupNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "dynamic group %q not found", id)
}

func toDynamicGroupInfo(dg *dynamicGroup) *DynamicGroupInfo {
	return &DynamicGroupInfo{
		ID:             dg.ID,
		CompartmentID:  dg.Scope.Compartment,
		Name:           dg.Name,
		Description:    dg.Description,
		MatchingRule:   dg.MatchingRule,
		TimeCreated:    dg.TimeCreated,
		LifecycleState: lifecycleActive,
		FreeformTags:   copyTags(dg.FreeformTags),
	}
}
