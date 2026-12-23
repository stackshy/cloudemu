package grafana

import (
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// The helpers in this file expect the caller to hold m.mu: for reading in
// lookup and observe, for writing in the others.

// beginStatus makes a workspace report a transitional status until it settles.
// It does nothing unless config.Options.AsyncSettle is set.
func (m *Mock) beginStatus(id, status string) {
	m.status.Begin(id, status, m.now(), m.opts.SettleDuration(settle.DefaultGrafanaWorkspaceSettle))
}

// gone reports whether a workspace has finished deleting.
func (m *Mock) gone(id string) bool {
	return m.deleting[id] && m.status.Settled(id, m.now())
}

// lookup returns a stored workspace with its current status. The result shares
// slices and maps with the store: copy it before it leaves the lock.
func (m *Mock) lookup(id string) (driver.Workspace, bool) {
	w, ok := m.workspaces.Get(id)
	if !ok || m.gone(id) {
		return driver.Workspace{}, false
	}

	w.Status = m.status.State(id, m.now(), w.Status)

	return w, true
}

// requireActive returns a workspace that can be changed: AWS refuses changes
// while a workspace is being created, updated or deleted.
func (m *Mock) requireActive(id string) (*driver.Workspace, error) {
	m.purgeDeleted()

	w, ok := m.lookup(id)
	if !ok {
		return nil, notFound(id)
	}

	if w.Status != driver.StatusActive {
		return nil, notActive(id, w.Status)
	}

	return &w, nil
}

// changeWorkspace applies change to a private copy of an active workspace and
// stores it. The workspace reports status until the change settles; an empty
// status changes it at once. It takes the write lock itself.
func (m *Mock) changeWorkspace(id, status string, change func(*driver.Workspace) error) (*driver.Workspace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	current, err := m.requireActive(id)
	if err != nil {
		return nil, err
	}

	w := copyWorkspace(current)
	if err := change(&w); err != nil {
		return nil, err
	}

	w.Modified = m.now()
	m.workspaces.Set(id, w)

	if status != "" {
		m.beginStatus(id, status)
	}

	return m.describe(id)
}

// describe returns a copy of a workspace that is safe to hand out.
func (m *Mock) describe(id string) (*driver.Workspace, error) {
	w, ok := m.lookup(id)
	if !ok {
		return nil, notFound(id)
	}

	out := copyWorkspace(&w)

	return &out, nil
}

// remove deletes a workspace and everything in it.
func (m *Mock) remove(id string) {
	m.workspaces.Delete(id)
	m.status.Clear(id)
	delete(m.deleting, id)
	delete(m.access, id)
}

// purgeDeleted drops the workspaces that have finished deleting.
func (m *Mock) purgeDeleted() {
	for id := range m.deleting {
		if m.gone(id) {
			m.remove(id)
		}
	}
}
