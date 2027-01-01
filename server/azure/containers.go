package azure

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/providers"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/server/azure/subscriptions"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// containerChecker checks the containers of a resource before its handler
// runs: the subscription must exist and have the resource provider registered,
// and the resource group must exist and take the write. ARM does all of it
// before it looks at the type. Without a subscription store every id exists, and
// without a providers handler no namespace needs registering.
type containerChecker struct {
	subscriptions subscriptions.Backend
	registrations *providers.Handler
	groups        *resourcegroups.Handler
}

func newContainerChecker(subs subscriptions.Backend, p *providers.Handler, rg *resourcegroups.Handler) containerChecker {
	return containerChecker{subscriptions: subs, registrations: p, groups: rg}
}

// Check implements server.ContainerChecker.
func (k containerChecker) Check(ctx context.Context, c *server.Call) error {
	if !isControlPlane(c.Resource) {
		return nil
	}

	if err := k.checkSubscription(ctx, c.Scope.Scope.Subscription); err != nil {
		return err
	}

	rp, ok := azurearm.ParsePath(c.Resource)
	if !ok || rp.Provider == "" {
		return nil
	}

	if k.registrations != nil && needsRegistration(c.Operation, rp.Provider, c.Resource) {
		if ok, msg := k.registrations.AdmitWrite(rp.Subscription, rp.Provider); !ok {
			return cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonNotRegistered, msg)
		}
	}

	return k.checkGroup(ctx, verbOf(c.Operation), rp.Subscription, rp.ResourceGroup)
}

// checkSubscription refuses a call in a subscription that does not exist.
func (k containerChecker) checkSubscription(ctx context.Context, id string) error {
	if k.subscriptions == nil || id == "" {
		return nil
	}

	if _, ok := k.subscriptions.State(ctx, scope.Scope{Subscription: id}); !ok {
		return subdriver.NotFound(id)
	}

	return nil
}

// checkGroup checks the resource group a resource lives in. A call on the
// group itself has no provider and does not get here, so a group can always be
// created.
func (k containerChecker) checkGroup(ctx context.Context, verb, subscription, group string) error {
	if group == "" {
		return nil
	}

	st, ok := k.groups.State(ctx, subscription, group)
	if !ok {
		return cerrors.NewReasonf(cerrors.NotFound, azurearm.ReasonResourceGroupNotFound,
			"Resource group '%s' could not be found.", group)
	}

	return refuseContainerWrite(verb, group, st)
}
