package logging

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// CreateGroup creates a log group. OCI-only: the portable driver has no
// compartment or description.
//
//cloudemu:operation workrequest
func (m *Mock) CreateGroup(_ context.Context, spec driver.OCILogGroupSpec) (*driver.OCILogGroup, error) {
	if err := ocierr.RequireCompartment(spec.CompartmentID); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.createGroup(spec)
}

// createGroup is CreateGroup with mu already held.
func (m *Mock) createGroup(spec driver.OCILogGroupSpec) (*driver.OCILogGroup, error) {
	if err := ocierr.Required("log group displayName", spec.DisplayName); err != nil {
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

	return g.Clone(), nil
}

// GetGroup returns a log group by OCID.
func (m *Mock) GetGroup(_ context.Context, id string) (*driver.OCILogGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	g, ok := m.groups.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "log group %q not found", id)
	}

	return g.Clone(), nil
}

// ListGroups returns the log groups in a compartment, optionally narrowed to
// one display name. Matching is exact: real OCI descends the compartment tree
// only when the caller asks it to.
func (m *Mock) ListGroups(_ context.Context, compartmentID, displayName string) ([]driver.OCILogGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := ocierr.RequireCompartment(compartmentID); err != nil {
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

		out = append(out, *g.Clone())
	}

	return out, nil
}

// UpdateGroup replaces the mutable fields of a log group.
//
//cloudemu:operation workrequest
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
	}

	return m.changeGroup(id, func(edit *driver.OCILogGroup) {
		if u.DisplayName != nil {
			edit.DisplayName = *u.DisplayName
		}

		if u.Description != nil {
			edit.Description = *u.Description
		}

		if u.FreeformTags != nil {
			edit.FreeformTags = copyTags(u.FreeformTags)
		}
	}), nil
}

// changeGroup edits the log group stored under id, stamps it as modified and
// returns it. Callers hold m.mu and have found the group.
func (m *Mock) changeGroup(id string, fn func(*driver.OCILogGroup)) *driver.OCILogGroup {
	var out *driver.OCILogGroup

	m.groups.Update(id, func(g *driver.OCILogGroup) *driver.OCILogGroup {
		fn(g)
		g.TimeLastModified = m.now()
		out = g.Clone()

		return g
	})

	return out
}

// DeleteGroup deletes an empty log group. Real OCI refuses to delete a group
// that still holds logs, so this does too; the portable DeleteLogGroup is the
// path that cascades. It returns the group it deleted.
//
//cloudemu:operation workrequest
func (m *Mock) DeleteGroup(_ context.Context, id string) (*driver.OCILogGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	g, ok := m.groups.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "log group %q not found", id)
	}

	if n := len(m.logsIn(id)); n > 0 {
		return nil, cerrors.Newf(cerrors.FailedPrecondition,
			"log group %q still holds %d log(s); delete them before the group", id, n)
	}

	m.groups.Delete(id)

	out := g.Clone()

	return out, nil
}

// MoveGroup moves a log group and its logs to another compartment.
//
//cloudemu:operation workrequest
func (m *Mock) MoveGroup(_ context.Context, id, compartmentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := ocierr.RequireCompartment(compartmentID); err != nil {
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

	m.changeGroup(id, func(edit *driver.OCILogGroup) { edit.CompartmentID = compartmentID })
	m.moveLogsOf(id, compartmentID)

	return nil
}

// moveLogsOf carries a group's logs into its new compartment. Callers hold
// m.mu.
func (m *Mock) moveLogsOf(groupID, compartmentID string) {
	for _, rec := range m.logsIn(groupID) {
		m.logs.Update(rec.Log.ID, func(rec *logRecord) *logRecord {
			moveLogTo(&rec.Log, compartmentID)

			return rec
		})
	}
}

// moveLogTo places a log and its configuration in a compartment.
func moveLogTo(l *driver.OCILog, compartmentID string) {
	l.CompartmentID = compartmentID

	if l.Configuration != nil {
		l.Configuration.CompartmentID = compartmentID
	}
}
