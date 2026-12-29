package synapse

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

// defaultRuntimeType is the type of a runtime whose properties name none.
const defaultRuntimeType = "Managed"

func integrationRuntimes() childKind[driver.IntegrationRuntime] {
	return childKind[driver.IntegrationRuntime]{
		noun: "integration runtime", segment: "integrationRuntimes",
		in:    func(d *workspaceData) map[string]driver.IntegrationRuntime { return d.IntegrationRuntimes },
		fresh: func(id, name string) driver.IntegrationRuntime { return driver.IntegrationRuntime{ID: id, Name: name} },
	}
}

// CreateOrUpdateIntegrationRuntime creates or replaces an integration runtime.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateIntegrationRuntime(
	_ context.Context, ws driver.WorkspaceRef, name string, properties json.RawMessage,
) (*driver.IntegrationRuntime, error) {
	return putChild(m, integrationRuntimes(), ws, name, func(ir *driver.IntegrationRuntime) {
		ir.Properties = slices.Clone(properties)
	})
}

// GetIntegrationRuntime returns one integration runtime.
func (m *Mock) GetIntegrationRuntime(
	_ context.Context, ws driver.WorkspaceRef, name string,
) (*driver.IntegrationRuntime, error) {
	return getChild(m, integrationRuntimes(), ws, name)
}

// DeleteIntegrationRuntime deletes an integration runtime.
//
//cloudemu:operation arm
func (m *Mock) DeleteIntegrationRuntime(ctx context.Context, ws driver.WorkspaceRef, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ws.Subscription, ws.ResourceGroup, "Microsoft.Synapse/workspaces/integrationRuntimes",
		ws.Name, name)

	return deleteChild(m, integrationRuntimes(), ws, name)
}

// ListIntegrationRuntimes returns the integration runtimes of a workspace,
// ordered by name.
func (m *Mock) ListIntegrationRuntimes(_ context.Context, ws driver.WorkspaceRef) ([]driver.IntegrationRuntime, error) {
	return listChildren(m, integrationRuntimes(), ws)
}

// StartIntegrationRuntime starts an integration runtime and returns its
// status.
//
//cloudemu:operation arm
func (m *Mock) StartIntegrationRuntime(
	_ context.Context, ws driver.WorkspaceRef, name string,
) (*driver.IntegrationRuntimeStatus, error) {
	ir, d, err := findChild(m, integrationRuntimes(), ws, name)
	if err != nil {
		return nil, err
	}

	return &driver.IntegrationRuntimeStatus{
		Name: ir.Name, Type: runtimeType(ir.Properties), State: driver.IntegrationRuntimeStarted, WorkspaceName: d.Workspace.Name,
	}, nil
}

// StopIntegrationRuntime stops an integration runtime. A read of a runtime
// reports no run state, so there is nothing to record.
//
//cloudemu:operation arm
func (m *Mock) StopIntegrationRuntime(_ context.Context, ws driver.WorkspaceRef, name string) error {
	_, err := getChild(m, integrationRuntimes(), ws, name)

	return err
}

func runtimeType(properties json.RawMessage) string {
	var p struct {
		Type string `json:"type"`
	}

	if err := json.Unmarshal(properties, &p); err != nil || p.Type == "" {
		return defaultRuntimeType
	}

	return p.Type
}
