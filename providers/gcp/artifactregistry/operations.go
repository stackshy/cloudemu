package artifactregistry

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	verbCreate = "create"
	verbDelete = "delete"
)

// The describe functions of the methods marked //cloudemu:operation. An
// update of a repository answers the repository itself, so it leaves none.

func (m *Mock) createRepositoryOperation(
	ctx context.Context, cfg driver.RepositoryConfig, out *driver.Repository,
) (opdriver.Start, bool) {
	raw, err := json.Marshal(out)
	if err != nil {
		return opdriver.Start{}, false
	}

	return m.operation(ctx, verbCreate, "/repositories/"+cfg.Name, raw), true
}

func (m *Mock) deleteRepositoryOperation(ctx context.Context, name string, _ bool) (opdriver.Start, bool) {
	return m.operation(ctx, verbDelete, "/repositories/"+name, nil), true
}

func (m *Mock) deleteImageOperation(ctx context.Context, repository, reference string) (opdriver.Start, bool) {
	return m.operation(ctx, verbDelete, "/repositories/"+repository+"/packages/"+reference, nil), true
}

// operation describes the operation that did verb on the resource at path
// below the location the call addressed.
func (m *Mock) operation(ctx context.Context, verb, path string, result json.RawMessage) opdriver.Start {
	parent := scope.LocationOr(ctx, m.opts.ProjectID, m.opts.Region)

	return opdriver.Start{
		Name:    parent + "/operations/" + idgen.GCPOperationID(m.opts.Clock.Now()),
		Service: driver.ArtifactRegistryOperationService,
		Parent:  parent,
		Type:    verb,
		Target:  parent + path,
		Result:  result,
	}
}
