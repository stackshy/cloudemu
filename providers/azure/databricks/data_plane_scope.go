package databricks

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.WorkspaceResolver = (*Mock)(nil)

// workspaceKey is the id of a workspace as the data-plane stores use it: they
// keep an object under "<workspace id>/<object id>".
type workspaceKey string

// defaultWorkspace returns the workspace of calls that name none. It is not an
// ARM resource, so only its data exists.
func defaultWorkspace() workspaceKey { return workspaceKey(workspaceID("")) }

func (k workspaceKey) prefix() string { return string(k) + "/" }

func (k workspaceKey) key(id string) string { return k.prefix() + id }

// ResolveWorkspace returns the id of the workspace ref names: its host, its ARM
// id, or the default workspace for "".
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) ResolveWorkspace(_ context.Context, ref string) (string, error) {
	if ref == "" {
		return string(defaultWorkspace()), nil
	}

	var id string

	found := m.workspaces.Any(func(_ string, ws *driver.Workspace) bool {
		if !strings.EqualFold(ws.WorkspaceURL, ref) && !strings.EqualFold(ws.ID, ref) {
			return false
		}

		id = ws.WorkspaceID

		return true
	})
	if !found {
		return "", errors.Newf(errors.NotFound, "no workspace at %s", ref)
	}

	return id, nil
}

// openWorkspace returns the store key of the workspace with an id, or of the
// default workspace for "". The workspace cannot be deleted until done is
// called, so nothing is written to a workspace that is gone.
func (m *Mock) openWorkspace(id string) (ws workspaceKey, done func(), err error) {
	ws = defaultWorkspace()

	m.dataPlaneMu.RLock()

	if id == "" || id == string(ws) {
		return ws, m.dataPlaneMu.RUnlock, nil
	}

	if !m.workspaces.Any(func(_ string, w *driver.Workspace) bool { return w.WorkspaceID == id }) {
		m.dataPlaneMu.RUnlock()

		return "", nil, errors.Newf(errors.NotFound, "workspace %s not found", id)
	}

	return workspaceKey(id), m.dataPlaneMu.RUnlock, nil
}

// workspaceHost returns the host of a workspace, or "" for the default
// workspace.
func (m *Mock) workspaceHost(ws workspaceKey) (host string) {
	m.workspaces.Any(func(_ string, w *driver.Workspace) bool {
		if w.WorkspaceID != string(ws) {
			return false
		}

		host = w.WorkspaceURL

		return true
	})

	return host
}

// dropWorkspace deletes the workspace stored under k with everything in it.
func (m *Mock) dropWorkspace(k string) bool {
	m.dataPlaneMu.Lock()
	defer m.dataPlaneMu.Unlock()

	ws, ok := m.workspaces.Get(k)
	if !ok {
		return false
	}

	m.workspaces.Delete(k)
	deletePrefix(m.privateEndpoints, k+"/")
	deletePrefix(m.vnetPeerings, k+"/")

	data := workspaceKey(ws.WorkspaceID).prefix()
	deletePrefix(m.pools, data)
	deletePrefix(m.clusters, data)
	deletePrefix(m.jobs, data)
	deletePrefix(m.runs, data)
	deletePrefix(m.policies, data)
	deletePrefix(m.libraries, data)
	deletePrefix(m.permissions, data)
	deletePrefix(m.secretScopes, data)
	deletePrefix(m.tokens, data)
	deletePrefix(m.gitCredentials, data)
	deletePrefix(m.workspaceFiles, data)
	deletePrefix(m.dbfs, data)
	deletePrefix(m.dbfsStreams, data)
	deletePrefix(m.repos, data)
	deletePrefix(m.warehouses, data)
	deletePrefix(m.principals, data)
	deletePrefix(m.pipelines, data)
	deletePrefix(m.serving, data)
	m.uc.assignments.Delete(ws.WorkspaceID)

	return true
}

func deletePrefix[V any](s *memstore.Store[V], prefix string) {
	_, _ = s.DeleteWhere(func(k string, _ V) (bool, error) { return strings.HasPrefix(k, prefix), nil })
}

// rangeWorkspace calls fn for every object of a workspace, in id order.
func rangeWorkspace[V any](s *memstore.Store[V], ws workspaceKey, fn func(id string, v V)) {
	s.RangeFrom(ws.prefix(), 0, func(k string, v V) bool {
		id, ok := strings.CutPrefix(k, ws.prefix())
		if ok {
			fn(id, v)
		}

		return ok
	})
}

// listWorkspace returns a copy of every object of a workspace, in id order.
func listWorkspace[V any](s *memstore.Store[*V], ws workspaceKey) []V {
	out := []V{}

	rangeWorkspace(s, ws, func(_ string, v *V) { out = append(out, *v) })

	return out
}
