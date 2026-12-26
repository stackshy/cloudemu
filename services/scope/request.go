package scope

import "context"

// Request is what one call addressed. Server code stamps it on the request
// context and providers read it back, so the region, project, account and
// cluster of a call travel on one carrier instead of one context key each.
type Request struct {
	// Scope is the container (subscription and resource group, project,
	// compartment) the call's resources live in.
	Scope Scope
	// Account is the account the call acts in.
	Account string
	// Region is the AWS region from the SigV4 credential scope, or the GCP
	// location from the request path.
	Region string
	// Project is the GCP project from the request path.
	Project string
	// Cluster is the Kubernetes cluster a data-plane call targets.
	Cluster string
	// DataPlane is the parent resource of an Azure data-plane call.
	DataPlane DataPlaneParent

	allProjects bool
}

type requestKey struct{}

// WithRequest returns a copy of ctx carrying req.
//
//nolint:gocritic // req is by value: the carrier stores a copy so later edits by the caller do not leak in.
func WithRequest(ctx context.Context, req Request) context.Context {
	return context.WithValue(ctx, requestKey{}, req)
}

// FromContext returns the Request on ctx. ok is false when nothing was stamped.
func FromContext(ctx context.Context) (Request, bool) {
	req, ok := ctx.Value(requestKey{}).(Request)

	return req, ok
}

// WithProject returns a copy of ctx whose Request carries project and keeps
// every other field. The empty string and the GCP wildcards "_" and "-" are not
// stored, so ProjectOr falls back to the caller's default.
func WithProject(ctx context.Context, project string) context.Context {
	if project == "" || project == "_" || project == "-" {
		return ctx
	}

	req, _ := FromContext(ctx)
	req.Project = project

	return WithRequest(ctx, req)
}

// WithSubscription returns a copy of ctx whose Request carries the Azure
// subscription in its Scope and keeps every other field. An empty subscription
// is not stored.
func WithSubscription(ctx context.Context, subscription string) context.Context {
	if subscription == "" {
		return ctx
	}

	req, _ := FromContext(ctx)
	req.Scope.Subscription = subscription

	return WithRequest(ctx, req)
}

// WithAccount returns a copy of ctx whose Request carries account and keeps
// every other field. An empty account is not stored.
func WithAccount(ctx context.Context, account string) context.Context {
	if account == "" {
		return ctx
	}

	req, _ := FromContext(ctx)
	req.Account = account

	return WithRequest(ctx, req)
}

// WithCluster returns a copy of ctx whose Request carries cluster and keeps
// every other field. An empty cluster is not stored.
func WithCluster(ctx context.Context, cluster string) context.Context {
	if cluster == "" {
		return ctx
	}

	req, _ := FromContext(ctx)
	req.Cluster = cluster

	return WithRequest(ctx, req)
}

// WithCompartment returns a copy of ctx whose Request is scoped to an OCI
// compartment and keeps every other field. An empty compartment is not stored.
func WithCompartment(ctx context.Context, compartment string) context.Context {
	if compartment == "" {
		return ctx
	}

	req, _ := FromContext(ctx)
	req.Scope.Compartment = compartment

	return WithRequest(ctx, req)
}

// WithRegion returns a copy of ctx whose Request carries region and keeps every
// other field. An empty region is not stored, so RegionOr falls back to the
// caller's default.
func WithRegion(ctx context.Context, region string) context.Context {
	if region == "" {
		return ctx
	}

	req, _ := FromContext(ctx)
	req.Region = region

	return WithRequest(ctx, req)
}

// ProjectOr returns the project on ctx, or fallback when none was stamped.
// GCP providers pass their configured default project, so the typed Go API
// acts on it.
func ProjectOr(ctx context.Context, fallback string) string {
	if req, ok := FromContext(ctx); ok && req.Project != "" {
		return req.Project
	}

	return fallback
}

// CompartmentOr returns the compartment on ctx, or fallback when none was
// stamped. OCI providers whose driver has no compartment parameter pass their
// configured default compartment.
func CompartmentOr(ctx context.Context, fallback string) string {
	if req, ok := FromContext(ctx); ok && req.Scope.Compartment != "" {
		return req.Scope.Compartment
	}

	return fallback
}

// SubscriptionOr returns the Azure subscription on ctx, or fallback when none
// was stamped. Azure providers pass their configured subscription.
func SubscriptionOr(ctx context.Context, fallback string) string {
	if req, ok := FromContext(ctx); ok && req.Scope.Subscription != "" {
		return req.Scope.Subscription
	}

	return fallback
}

// RegionOr returns the region on ctx, or fallback when none was stamped. AWS
// providers pass their configured default region, so an unsigned request and
// the typed Go API act on it.
func RegionOr(ctx context.Context, fallback string) string {
	if req, ok := FromContext(ctx); ok && req.Region != "" {
		return req.Region
	}

	return fallback
}

// LocationOr returns the GCP location the call addressed,
// "projects/{p}/locations/{l}", with project and location for what was not
// stamped. An operation is polled in that location.
func LocationOr(ctx context.Context, project, location string) string {
	return "projects/" + ProjectOr(ctx, project) + "/locations/" + RegionOr(ctx, location)
}

// AllProjects returns a copy of ctx that asks list and scan operations to cover
// every project instead of one. Resource discovery, Cloud Asset, cost and
// in-use guards use it explicitly; every other call acts on one project.
func AllProjects(ctx context.Context) context.Context {
	req, _ := FromContext(ctx)
	req.allProjects = true

	return WithRequest(ctx, req)
}

// IsAllProjects reports whether ctx was marked with AllProjects.
func IsAllProjects(ctx context.Context) bool {
	req, _ := FromContext(ctx)

	return req.allProjects
}
