package servicebus

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const providerNamespace = "Microsoft.ServiceBus"

// The describe function of the method marked //cloudemu:operation.

func (*Mock) putNamespaceOperation(
	_ context.Context, ref driver.AzureNamespaceRef, _ *driver.AzureNamespaceInput, out *driver.AzureNamespace, _ bool,
) (opdriver.Start, bool) {
	loc := strings.ToLower(strings.ReplaceAll(out.Location, " ", ""))
	path := idgen.AzureOperationPath(ref.Subscription, loc, providerNamespace, idgen.UUID())

	return opdriver.ARMStart(path, providerNamespace, "createOrUpdate",
		idgen.AzureID(ref.Subscription, ref.ResourceGroup, providerNamespace, "namespaces", ref.Name)), true
}
