// Package synapse is an in-memory Azure Synapse Analytics control plane
// (Microsoft.Synapse/workspaces). A workspace record holds its SQL pools,
// Spark pools, integration runtimes and firewall rules, so deleting the workspace deletes
// them all.
package synapse

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

var (
	_ driver.Synapse     = (*Mock)(nil)
	_ snapshot.Versioned = (*Mock)(nil)
)

// provisioningSucceeded is the state every resource reports.
const provisioningSucceeded = "Succeeded"

// Mock is an in-memory Synapse control plane.
type Mock struct {
	containers.Reporter

	workspaces *memstore.Store[*workspaceData] // by lower-case subscription/group/name

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an empty Synapse mock.
func New() *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, workspaces: memstore.New[*workspaceData](counted)}
}

// workspaceData is a stored workspace with its children, each by its
// lower-case name, and whether its managed identity may control the SQL pools.
type workspaceData struct {
	Workspace           driver.Workspace                     `json:"workspace"`
	SQLPools            map[string]driver.SQLPool            `json:"sqlPools"`
	BigDataPools        map[string]driver.BigDataPool        `json:"bigDataPools"`
	IntegrationRuntimes map[string]driver.IntegrationRuntime `json:"integrationRuntimes"`
	SQLControl          driver.SettingState                  `json:"sqlControl"`
	FirewallRules       map[string]driver.FirewallRule       `json:"firewallRules"`
}

func workspaceKey(ref driver.WorkspaceRef) string {
	return strings.ToLower(ref.Subscription + "/" + ref.ResourceGroup + "/" + ref.Name)
}

func workspaceNotFound(name string) error {
	return cerrors.New(cerrors.NotFound, "workspace not found: "+name)
}

func parentNotFound(name string) error {
	return cerrors.NewReason(cerrors.NotFound, driver.ReasonParentNotFound, "workspace not found: "+name)
}

// childKind is one kind of workspace child.
type childKind[T memstore.Cloner[T]] struct {
	noun    string // in errors
	segment string // in the ARM id
	in      func(*workspaceData) map[string]T
	fresh   func(id, name string) T
}

func (k childKind[T]) notFound(name string) error {
	return cerrors.New(cerrors.NotFound, k.noun+" not found: "+name)
}

// findChild returns a child and its workspace. Both are shared and read-only.
func findChild[T memstore.Cloner[T]](
	m *Mock, k childKind[T], ws driver.WorkspaceRef, name string,
) (child T, d *workspaceData, err error) {
	d, ok := m.workspaces.Get(workspaceKey(ws))
	if !ok {
		return child, nil, parentNotFound(ws.Name)
	}

	child, ok = k.in(d)[strings.ToLower(name)]
	if !ok {
		return child, nil, k.notFound(name)
	}

	return child, d, nil
}

func getChild[T memstore.Cloner[T]](m *Mock, k childKind[T], ws driver.WorkspaceRef, name string) (*T, error) {
	child, _, err := findChild(m, k, ws, name)
	if err != nil {
		return nil, err
	}

	out := child.Clone()

	return &out, nil
}

func listChildren[T memstore.Cloner[T]](m *Mock, k childKind[T], ws driver.WorkspaceRef) ([]T, error) {
	d, ok := m.workspaces.Get(workspaceKey(ws))
	if !ok {
		return nil, parentNotFound(ws.Name)
	}

	children := k.in(d)
	out := make([]T, 0, len(children))

	for _, key := range slices.Sorted(maps.Keys(children)) {
		out = append(out, children[key].Clone())
	}

	return out, nil
}

// putChild changes a child atomically, creating it first when it is missing.
func putChild[T memstore.Cloner[T]](
	m *Mock, k childKind[T], ws driver.WorkspaceRef, name string, change func(*T),
) (*T, error) {
	return changeChild(m, k, ws, name, change, func(d *workspaceData) (T, error) {
		return k.fresh(d.Workspace.ID+"/"+k.segment+"/"+name, name), nil
	})
}

// editChild changes a child atomically; a missing one is NotFound.
func editChild[T memstore.Cloner[T]](
	m *Mock, k childKind[T], ws driver.WorkspaceRef, name string, change func(*T),
) (*T, error) {
	return changeChild(m, k, ws, name, change, func(*workspaceData) (none T, err error) {
		return none, k.notFound(name)
	})
}

func changeChild[T memstore.Cloner[T]](
	m *Mock, k childKind[T], ws driver.WorkspaceRef, name string,
	change func(*T), missing func(*workspaceData) (T, error),
) (*T, error) {
	var out T

	found, err := m.workspaces.Mutate(workspaceKey(ws), func(d **workspaceData) error {
		children, key := k.in(*d), strings.ToLower(name)

		child, ok := children[key]
		if !ok {
			var err error
			if child, err = missing(*d); err != nil {
				return err
			}
		}

		change(&child)

		children[key] = child
		out = child.Clone()

		return nil
	})

	switch {
	case !found:
		return nil, parentNotFound(ws.Name)
	case err != nil:
		return nil, err
	}

	return &out, nil
}

// deleteChild deletes a child. Under a missing workspace there is nothing to
// delete, which is not an error.
func deleteChild[T memstore.Cloner[T]](m *Mock, k childKind[T], ws driver.WorkspaceRef, name string) (existed bool, err error) {
	_, err = m.workspaces.Mutate(workspaceKey(ws), func(d **workspaceData) error {
		children, key := k.in(*d), strings.ToLower(name)
		_, existed = children[key]
		delete(children, key)

		return nil
	})

	return existed, err
}

// Generation counts the writes of the whole state.
func (m *Mock) Generation() uint64 { return m.writes.Load() }

// Snapshot saves every workspace with its SQL pools, Spark pools, integration
// runtimes and firewall rules.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	data, err := m.workspaces.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("synapse: snapshot workspaces: %w", err)
	}

	return snapshot.Encoded(json.RawMessage(data))
}

// Restore loads the saved workspaces under their names.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	if len(seg.State) == 0 {
		return nil
	}

	if err := m.workspaces.LoadSnapshot(seg.State); err != nil {
		return fmt.Errorf("synapse: restore workspaces: %w", err)
	}

	for _, key := range m.workspaces.Keys() {
		m.workspaces.Update(key, withChildMaps)
	}

	return nil
}

// withChildMaps allocates the child maps a snapshot leaves out, so a restored
// workspace takes new children.
func withChildMaps(d *workspaceData) *workspaceData {
	if d.SQLPools == nil {
		d.SQLPools = map[string]driver.SQLPool{}
	}

	if d.BigDataPools == nil {
		d.BigDataPools = map[string]driver.BigDataPool{}
	}

	if d.IntegrationRuntimes == nil {
		d.IntegrationRuntimes = map[string]driver.IntegrationRuntime{}
	}

	if d.FirewallRules == nil {
		d.FirewallRules = map[string]driver.FirewallRule{}
	}

	return d
}
