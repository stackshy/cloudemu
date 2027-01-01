package loadtesting

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// operationLocation is the region segment in the poll URL of a delete.
const operationLocation = "global"

// deleteOperation describes the operation ARM answers a delete with. A delete
// that found nothing starts none.
func (*Mock) deleteOperation(_ context.Context, sub, rg, name string, existed bool) (opdriver.Start, bool) {
	const namespace = "Microsoft.LoadTestService"

	return opdriver.ARMStart(idgen.AzureOperationPath(sub, operationLocation, namespace, idgen.UUID()),
		namespace, "delete", idgen.AzureID(sub, rg, namespace, "loadTests", name)), existed
}
