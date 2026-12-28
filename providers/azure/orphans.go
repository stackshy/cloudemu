package azure

import (
	"context"
	"errors"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// orphans finds the resources in a resource group that does not exist. The
// resource list names the groups to look at. The services then say what they
// hold there, because the list files a resource without a recorded group under
// a made-up one.
type orphans struct {
	ids   func(ctx context.Context) ([]string, error)
	holds func(ctx context.Context, s scope.Scope) ([]string, error)
	// subscription is the one the list names for a service that does not record
	// its own: a group of any subscription then counts, by its name.
	subscription string
	named        func(group string) bool
}

var _ scope.Validator = orphans{}

// Orphans implements scope.Validator. It names one resource per service and
// group.
func (o orphans) Orphans(ctx context.Context, live scope.Containers) []string {
	ids, err := o.ids(ctx)
	if err != nil {
		return []string{"the resource list: " + err.Error()}
	}

	var out []string

	seen := map[scope.Scope]bool{}

	for _, id := range ids {
		at, ok := groupOf(id)
		if !ok || seen[at] {
			continue
		}

		seen[at] = true

		if _, ok := live.State(ctx, at); ok || at.Subscription == o.subscription && o.named(at.ResourceGroup) {
			continue
		}

		held, err := o.holds(ctx, at)
		if err != nil {
			held = append(held, "resource group "+at.ResourceGroup+": "+err.Error())
		}

		out = append(out, held...)
	}

	return out
}

// groupOf is the subscription and resource group of an ARM id, and false for an
// id outside a resource group.
func groupOf(id string) (scope.Scope, bool) {
	segs := strings.Split(id, "/")
	// /subscriptions/{sub}/resourceGroups/{group}/providers/...
	const groupAt, minSegs = 4, 6
	if len(segs) < minSegs || !strings.EqualFold(segs[groupAt-1], "resourceGroups") {
		return scope.Scope{}, false
	}

	return scope.Scope{Subscription: segs[groupAt-2], ResourceGroup: segs[groupAt]}, true
}

// heldIn returns the id of one resource of every service that has some in s.
func (p *Provider) heldIn(ctx context.Context, s scope.Scope) ([]string, error) {
	var (
		out  []string
		errs []error
	)

	for _, m := range p.members() {
		id, err := m.Holds(ctx, s)
		if err != nil {
			errs = append(errs, err)
		}

		if id != "" {
			out = append(out, id)
		}
	}

	return out, errors.Join(errs...)
}
