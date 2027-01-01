package search

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// operationLocation is the region segment in the poll URL of a search service action.
const operationLocation = "global"

func (m *Mock) reconcileNSPConfigurationOperation(ctx context.Context, rg, name, configName string) (opdriver.Start, bool) {
	s := opdriver.ARMStart(
		idgen.AzureOperationPath(scope.SubscriptionOr(ctx, m.opts.AccountID), operationLocation, searchProvider, idgen.UUID()),
		searchProvider, "reconcile", m.svcChildID(rg, name, "networkSecurityPerimeterConfigurations/"+configName))
	s.ResultPath = s.Name // ARM answers reconcile with 202 + Location only.

	return s, true
}
