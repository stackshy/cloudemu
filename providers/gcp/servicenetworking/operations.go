package servicenetworking

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

const (
	verbCreate = "create"
	verbUpdate = "update"
	verbDelete = "delete"
)

func (m *Mock) connectOperation(_ context.Context, _ driver.ConnectionConfig, out *driver.Connection) (opdriver.Start, bool) {
	return m.connectionOperation(verbCreate, out)
}

func (m *Mock) updateConnectionOperation(_ context.Context, _ driver.ConnectionConfig, out *driver.Connection) (opdriver.Start, bool) {
	return m.connectionOperation(verbUpdate, out)
}

func (m *Mock) deleteConnectionOperation(_ context.Context, network string) (opdriver.Start, bool) {
	// The interceptor supplies the original argument, which may be a self link.
	if name, err := networkName(network); err == nil {
		network = name
	}

	return m.operation(verbDelete, network, nil), true
}

func (m *Mock) deleteServiceConnectionOperation(ctx context.Context, _, _, network string) (opdriver.Start, bool) {
	return m.deleteConnectionOperation(ctx, network)
}

func (m *Mock) connectionOperation(verb string, c *driver.Connection) (opdriver.Start, bool) {
	raw, err := json.Marshal(c)
	if err != nil {
		return opdriver.Start{}, false
	}

	return m.operation(verb, c.Network, raw), true
}

// operation describes the operation that did verb on the connection of
// network. Its name is at the root of the API and its parent the network's
// project.
func (m *Mock) operation(verb, network string, result json.RawMessage) opdriver.Start {
	project := m.opts.ProjectID
	if rest, ok := strings.CutPrefix(network, "projects/"); ok {
		project, _, _ = strings.Cut(rest, "/")
	}

	return opdriver.Start{
		Name:    driver.OperationPrefix + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: driver.OperationService,
		Parent:  "projects/" + project,
		Type:    verb,
		Target:  network,
		Result:  result,
	}
}
