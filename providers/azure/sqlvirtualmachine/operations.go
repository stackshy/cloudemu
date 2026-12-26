package sqlvirtualmachine

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// The describe functions of the methods marked //cloudemu:operation: the
// operation ARM answers each call with.

func operation(sub, location, verb, target string) opdriver.Start {
	loc := strings.ToLower(strings.ReplaceAll(location, " ", ""))

	return opdriver.ARMStart(idgen.AzureOperationPath(sub, loc, providerNamespace, idgen.UUID()), providerNamespace, verb, target)
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) createOrUpdateOperation(_ context.Context, _, _, _ string, _ *Input, out Record, _ bool) (opdriver.Start, bool) {
	return operation(out.Subscription, out.Location, "createOrUpdate", out.ARMID()), true
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (*Mock) updateTagsOperation(_ context.Context, _, _, _ string, _ map[string]string, out Record) (opdriver.Start, bool) {
	return operation(out.Subscription, out.Location, "update", out.ARMID()), true
}

func (*Mock) deleteOperation(_ context.Context, sub, rg, name string, existed bool) (opdriver.Start, bool) {
	return operation(sub, "global", "delete", (&Record{Subscription: sub, ResourceGroup: rg, Name: name}).ARMID()), existed
}
