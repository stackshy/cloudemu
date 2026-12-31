package apimanagement

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/apimanagement/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func serviceOperation(verb string, s *driver.Service) opdriver.Start {
	return operation(s.Subscription, s.Location, verb, s.ARMID())
}

// deleteOperation describes the delete of a service, whose location is gone
// with it.
func deleteOperation(sub, rg, name string) opdriver.Start {
	return operation(sub, "global", "delete", (&driver.Service{Subscription: sub, ResourceGroup: rg, Name: name}).ARMID())
}

func operation(sub, location, verb, target string) opdriver.Start {
	loc := strings.ToLower(strings.ReplaceAll(location, " ", ""))

	poll := idgen.AzureOperationPath(sub, loc, driver.ProviderNamespace, idgen.UUID())

	return opdriver.ARMStart(poll, driver.ProviderNamespace, verb, target)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateServiceOperation(
	_ context.Context, _, _, _, _ string, _ *driver.ServiceInput, out driver.Service, _ bool,
) (opdriver.Start, bool) {
	return serviceOperation("createOrUpdate", &out), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) updateServiceOperation(_ context.Context, _, _, _ string, _ *driver.ServiceInput, out driver.Service) (opdriver.Start, bool) {
	return serviceOperation("update", &out), true
}

func (*Mock) deleteServiceOperation(_ context.Context, sub, rg, name string, existed bool) (opdriver.Start, bool) {
	return deleteOperation(sub, rg, name), existed
}

func (*Mock) deleteServiceIfMatchOperation(_ context.Context, sub, rg, name, _ string, existed bool) (opdriver.Start, bool) {
	return deleteOperation(sub, rg, name), existed
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) purgeDeletedServiceOperation(_ context.Context, sub, location, _ string, out driver.DeletedService) (opdriver.Start, bool) {
	return operation(sub, location, "purge", out.ARMID()), true
}
