package signalr

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/signalr/driver"
)

const (
	// OperationRegenerateKey is the type of the operation RegenerateKey starts.
	// Its Result is the updated driver.SignalR.
	OperationRegenerateKey = "regenerateKey"

	// operationLocation is the region segment in the poll URL of an operation.
	operationLocation = "global"
)

// regenerateKeyOperation describes the operation ARM answers a key rotation
// with. The poll of its Location URL returns the keys.
//
//nolint:gocritic // hugeParam: the generated call passes the driver's result by value
func (*Mock) regenerateKeyOperation(_ context.Context, sub, rg, name, _ string, out driver.SignalR) (opdriver.Start, bool) {
	result, err := json.Marshal(out)
	if err != nil {
		return opdriver.Start{}, false
	}

	s := opdriver.ARMStart(idgen.AzureOperationPath(sub, operationLocation, driver.ProviderNamespace, idgen.UUID()),
		driver.ProviderNamespace, OperationRegenerateKey,
		idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ResourceType, name))
	s.ResultPath = s.Name // ARM answers with Location only
	s.Result = result

	return s, true
}
