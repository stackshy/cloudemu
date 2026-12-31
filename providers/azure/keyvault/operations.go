package keyvault

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const providerNamespace = "Microsoft.KeyVault"

// The describe function of the method marked //cloudemu:operation.

func (*Mock) purgeDeletedVaultOperation(_ context.Context, subscription, location, name string) (opdriver.Start, bool) {
	s := opdriver.ARMStart(idgen.AzureLocationPath(subscription, location, providerNamespace, "operationResults", idgen.UUID()),
		providerNamespace, "purge", "/subscriptions/"+subscription+"/providers/"+providerNamespace+"/locations/"+location+"/deletedVaults/"+name)
	s.ResultPath = s.Name // ARM answers a purge with Location only

	return s, true
}
