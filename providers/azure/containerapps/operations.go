package containerapps

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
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

	return opdriver.ARMStart(idgen.AzureOperationPath(sub, loc, providerNamespace, idgen.UUID()), providerNamespace, "create", target)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateEnvironmentOperation(
	_ context.Context, _, _, _ string, _ EnvironmentInput, out Environment, created bool,
) (opdriver.Start, bool) {
	if !created {
		return opdriver.Start{}, false
	}

	return createOperation(out.Subscription, out.Location, out.ARMID()), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateAppOperation(
	_ context.Context, _, _, _ string, _ *AppInput, out ContainerApp, created bool,
) (opdriver.Start, bool) {
	if !created {
		return opdriver.Start{}, false
	}

	return createOperation(out.Subscription, out.Location, out.ARMID()), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateJobOperation(_ context.Context, _, _, _ string, _ *JobInput, out Job, created bool) (opdriver.Start, bool) {
	if !created {
		return opdriver.Start{}, false
	}

	return createOperation(out.Subscription, out.Location, out.ARMID()), true
}
