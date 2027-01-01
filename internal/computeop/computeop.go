// Package computeop describes the operations of the Compute Engine API. Its
// resources live in three providers (compute, vpc and loadbalancer), and all
// of them answer a change with the same compute#operation.
package computeop

import (
	"cmp"
	"context"
	"regexp"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// Service is the Service of every compute operation record.
const Service = "compute"

const (
	// ScopeGlobal is the scope of the global resources of a project.
	ScopeGlobal = "global"
	// ScopeOrganization is the scope of hierarchical firewall policies, which
	// belong to no project.
	ScopeOrganization = "locations/global"
	// CollectionProjects marks a change to the project itself.
	CollectionProjects = "projects"
)

// Change names one change to a compute resource. Paths are relative to
// /compute/v1/.
type Change struct {
	Project string
	// Scope is "zones/z", "regions/r", ScopeGlobal or ScopeOrganization.
	Scope      string
	Collection string // "instances"
	Name       string
	TargetID   string
	Type       string // "insert"
	// RequestID is the requestId of the API request, empty when it has none.
	RequestID string
	// NamePrefix starts the operation's name. gcloud reads the organization of
	// a firewall policy change out of it.
	NamePrefix string
}

type requestKey struct{}

// WithRequest puts the change an API request asks for in ctx. A provider knows
// a disk by its own id, and several API verbs end in one provider call, so
// Describe takes the URL's names and verb from here.
//
//nolint:gocritic // ctx keeps its own copy
func WithRequest(ctx context.Context, c Change) context.Context {
	return context.WithValue(ctx, requestKey{}, c)
}

// Request returns the change WithRequest put in ctx.
func Request(ctx context.Context) (Change, bool) {
	c, ok := ctx.Value(requestKey{}).(Change)
	return c, ok
}

// Describe is the operation of the change c a provider made at now. The API
// request in ctx wins over what the provider knows; a library call has none.
// ok is false when the target has no name: a library delete by provider id
// leaves nothing to name it by, and a resource made on the way to the
// requested one is not the request's operation.
//
//nolint:gocritic // c is changed here
func Describe(ctx context.Context, now time.Time, c Change) (s opdriver.Start, ok bool) {
	if req, found := Request(ctx); found {
		if req.Collection == c.Collection {
			req.Name = cmp.Or(req.Name, c.Name)
			req.TargetID = c.TargetID
		}

		req.NamePrefix = cmp.Or(req.NamePrefix, c.NamePrefix)
		c = req
	}

	if c.Name == "" || c.Scope == "" {
		return opdriver.Start{}, false
	}

	return opdriver.Start{
		Name:      c.Parent() + "/operations/" + c.NamePrefix + idgen.GCPOperationID(now),
		Kind:      opdriver.KindCompute,
		Service:   Service,
		Parent:    c.Parent(),
		Type:      c.Type,
		Target:    c.Target(),
		TargetID:  c.TargetID,
		RequestID: c.RequestID,
	}, true
}

// Parent is the scope the operation is listed in.
//
//nolint:gocritic // read-only value method
func (c Change) Parent() string {
	if c.Scope == ScopeOrganization {
		return c.Scope
	}

	return "projects/" + c.Project + "/" + c.Scope
}

// Target is the path of the changed resource.
//
//nolint:gocritic // read-only value method
func (c Change) Target() string {
	if c.Collection == CollectionProjects {
		return "projects/" + c.Project
	}

	return c.Parent() + "/" + c.Collection + "/" + c.Name
}

var zoneName = regexp.MustCompile(`^[a-z]+-[a-z]+\d+-[a-z]$`)

// ScopeOf is the Scope of a zone or region name, or of "global" and "".
func ScopeOf(location string) string {
	switch {
	case location == "" || location == ScopeGlobal:
		return ScopeGlobal
	case zoneName.MatchString(location):
		return "zones/" + location
	default:
		return "regions/" + location
	}
}
