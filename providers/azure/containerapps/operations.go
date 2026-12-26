package containerapps

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/containerapps/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// defaultOperationLocation is the location of an operation on a resource that
// has none.
const defaultOperationLocation = "eastus"

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.
// ARM replaces an existing resource without one.

func createOperation(sub, location, target string) opdriver.Start {
	loc := cmp.Or(strings.ToLower(strings.ReplaceAll(location, " ", "")), defaultOperationLocation)

	poll := idgen.AzureOperationPath(sub, loc, driver.ProviderNamespace, idgen.UUID())

	return opdriver.ARMStart(poll, driver.ProviderNamespace, "create", target)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateEnvironmentOperation(
	_ context.Context, _, _, _ string, _ driver.EnvironmentInput, out driver.Environment, created bool,
) (opdriver.Start, bool) {
	if !created {
		return opdriver.Start{}, false
	}

	return createOperation(out.Subscription, out.Location, out.ARMID()), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateAppOperation(
	_ context.Context, _, _, _ string, _ *driver.AppInput, out driver.ContainerApp, created bool,
) (opdriver.Start, bool) {
	if !created {
		return opdriver.Start{}, false
	}

	return createOperation(out.Subscription, out.Location, out.ARMID()), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateJobOperation(
	_ context.Context, _, _, _ string, _ *driver.JobInput, out driver.Job, created bool,
) (opdriver.Start, bool) {
	if !created {
		return opdriver.Start{}, false
	}

	return createOperation(out.Subscription, out.Location, out.ARMID()), true
}
