package eventhub

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/eventhub/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const providerNamespace = "Microsoft.EventHub"

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func operation(ref driver.NamespaceRef, location, verb string) opdriver.Start {
	loc := strings.ToLower(strings.ReplaceAll(location, " ", ""))

	return opdriver.ARMStart(idgen.AzureOperationPath(ref.Subscription, loc, providerNamespace, idgen.UUID()), providerNamespace, verb,
		idgen.AzureID(ref.Subscription, ref.ResourceGroup, providerNamespace, "namespaces", ref.Name))
}

func (*Mock) createOrUpdateNamespaceOperation(
	_ context.Context, ref driver.NamespaceRef, _ driver.NamespaceInput, out *driver.Namespace, _ bool,
) (opdriver.Start, bool) {
	return operation(ref, out.Location, "createOrUpdate"), true
}

func (*Mock) deleteNamespaceOperation(_ context.Context, ref driver.NamespaceRef, existed bool) (opdriver.Start, bool) {
	return operation(ref, "global", "delete"), existed
}
