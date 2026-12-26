package logging

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// CreateGroup creates a log group. OCI-only: the portable driver has no
// compartment or description.
func (m *Mock) CreateGroup(_ context.Context, spec driver.OCILogGroupSpec) (*driver.OCILogGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createGroup(spec)
}

// createGroup is CreateGroup with mu already held.
func (m *Mock) createGroup(spec driver.OCILogGroupSpec) (*driver.OCILogGroup, error) {
	if err := requireName(spec.DisplayName, "log group displayName"); err != nil {
		return nil, err
	}

	compartment := m.compartmentOr(spec.CompartmentID)
	if _, ok := m.groupByName(compartment, spec.DisplayName); ok {
		return nil, cerrors.Newf(cerrors.AlreadyExists,
			"log group %q already exists in compartment %s", spec.DisplayName, compartment)
	}

	retention := spec.RetentionDays
	if retention == 0 {
		retention = defaultRetentionDays
	}

	now := m.now()
	g := &driver.OCILogGroup{
		ID:               m.newOCID(typeLogGroup),
		CompartmentID:    compartment,
		DisplayName:      spec.DisplayName,
		Description:      spec.Description,
		LifecycleState:   StateActive,
		TimeCreated:      now,
		TimeLastModified: now,
		FreeformTags:     copyTags(spec.FreeformTags),
		RetentionDays:    retention,
	}

	m.groups.Set(g.ID, g)

	out := cloneGroup(g)

	return &out, nil
}

// GetGroup returns a log group by OCID.
func (m *Mock) GetGroup(_ context.Context, id string) (*driver.OCILogGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	g, ok := m.groups.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "log group %q not found", id)
	}

	out := cloneGroup(g)

	return &out, nil
}

// ListGroups returns the log groups in a compartment, optionally narrowed to
// one display name. Matching is exact: real OCI descends the compartment tree
// only when the caller asks it to.
func (m *Mock) ListGroups(_ context.Context, compartmentID, displayName string) ([]driver.OCILogGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := requireName(compartmentID, compartmentIDName); err != nil {
		return nil, err
	}

	out := make([]driver.OCILogGroup, 0, m.groups.Len())

	for _, g := range m.groups.SortedValues() {
		if g.CompartmentID != compartmentID {
			continue
		}

		if displayName != "" && g.DisplayName != displayName {
			continue
		}

		out = append(out, cloneGroup(g))
	}

	return out, nil
}

// UpdateGroup replaces the mutable fields of a log group.
func (m *Mock) UpdateGroup(_ context.Context, id string, u driver.OCILogGroupUpdate) (*driver.OCILogGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	g, ok := m.groups.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "log group %q not found", id)
	}

	if u.DisplayName != nil && *u.DisplayName != g.DisplayName {
		if _, taken := m.groupByName(g.CompartmentID, *u.DisplayName); taken {
			return nil, cerrors.Newf(cerrors.AlreadyExists,
				"log group %q already exists in compartment %s", *u.DisplayName, g.CompartmentID)
		}

		g.DisplayName = *u.DisplayName
	}

	if u.Description != nil {
		g.Description = *u.Description
	}

	if u.FreeformTags != nil {
		g.FreeformTags = copyTags(u.FreeformTags)
	}

	g.TimeLastModified = m.now()

	out := cloneGroup(g)

	return &out, nil
}

// DeleteGroup deletes an empty log group. Real OCI refuses to delete a group
// that still holds logs, so this does too; the portable DeleteLogGroup is the
// path that cascades.
func (m *Mock) DeleteGroup(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.groups.Has(id) {
		return cerrors.Newf(cerrors.NotFound, "log group %q not found", id)
	}

	if n := len(m.logsIn(id)); n > 0 {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"log group %q still holds %d log(s); delete them before the group", id, n)
	}

	m.groups.Delete(id)

	return nil
}

// MoveGroup moves a log group and its logs to another compartment.
func (m *Mock) MoveGroup(_ context.Context, id, compartmentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := requireName(compartmentID, compartmentIDName); err != nil {
		return err
	}

	g, ok := m.groups.Get(id)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "log group %q not found", id)
	}

	if other, taken := m.groupByName(compartmentID, g.DisplayName); taken && other.ID != id {
		return cerrors.Newf(cerrors.AlreadyExists,
			"log group %q already exists in compartment %s", g.DisplayName, compartmentID)
	}

	g.CompartmentID = compartmentID
	g.TimeLastModified = m.now()
	m.moveLogsOf(id, compartmentID)

	return nil
}

// moveLogsOf carries a group's logs into its new compartment, replacing each
// configuration rather than writing through a pointer a reader may hold.
// Callers hold m.mu.
func (m *Mock) moveLogsOf(groupID, compartmentID string) {
	for _, rec := range m.logsIn(groupID) {
		rec.Log.CompartmentID = compartmentID

		if rec.Log.Configuration != nil {
			cfg := *rec.Log.Configuration
			cfg.CompartmentID = compartmentID
			rec.Log.Configuration = &cfg
		}
	}
}
