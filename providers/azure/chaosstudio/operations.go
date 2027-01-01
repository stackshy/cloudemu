package chaosstudio

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/chaosstudio/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	// operationLocation is the region segment in the poll URL of an operation.
	operationLocation = "global"

	namespace = "Microsoft.Chaos"
)

// deleteOperation describes the operation ARM answers a delete with. A delete
// that found nothing starts none.
func (*Mock) deleteOperation(_ context.Context, sub, rg, name string, existed bool) (opdriver.Start, bool) {
	return experimentOperation("delete", sub, rg, name), existed
}

// createOrUpdateOperation describes the operation ARM answers an update of an
// experiment with. A create is finished at once and starts none.
//
//nolint:gocritic // hugeParam: the generated call passes the driver's result by value
func (*Mock) createOrUpdateOperation(
	_ context.Context, sub, rg, name, _ string, _ *driver.Input, _ driver.Experiment, created bool,
) (opdriver.Start, bool) {
	return experimentOperation("update", sub, rg, name), !created
}

func experimentOperation(action, sub, rg, name string) opdriver.Start {
	return opdriver.ARMStart(idgen.AzureOperationPath(sub, operationLocation, namespace, idgen.UUID()),
		namespace, action, idgen.AzureID(sub, rg, namespace, "experiments", name))
}
