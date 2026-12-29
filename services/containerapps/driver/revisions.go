package driver

import (
	"context"
)

// Revisions manages the revisions of an app.
type Revisions interface {
	// ListRevisions returns the revision history of a container app, each with its
	// derived traffic weight and running state. Returns NotFound when the app does
	// not exist.
	ListRevisions(ctx context.Context, sub, rg, app string) ([]Revision, error)
	// GetRevision returns one revision of a container app. Returns NotFound when the
	// app or the revision does not exist.
	GetRevision(ctx context.Context, sub, rg, app, rev string) (Revision, error)
	// ActivateRevision marks a revision active. Returns NotFound when the app or the
	// revision does not exist.
	ActivateRevision(ctx context.Context, sub, rg, app, rev string) error
	// DeactivateRevision marks a revision inactive. Returns NotFound when the app or
	// the revision does not exist.
	DeactivateRevision(ctx context.Context, sub, rg, app, rev string) error
	// RestartRevision restarts a revision's replicas. The emulator holds no live
	// replicas, so this is a no-op beyond validating the app and revision exist.
	RestartRevision(ctx context.Context, sub, rg, app, rev string) error
}

// TrafficWeight is one entry of an app's ingress traffic split: it routes a
// share of inbound requests to a named revision (or the latest revision).
type TrafficWeight struct {
	RevisionName   string `json:"revisionName,omitempty"`
	Weight         int32  `json:"weight"`
	Label          string `json:"label,omitempty"`
	LatestRevision bool   `json:"latestRevision,omitempty"`
}

// Revision is a point-in-time snapshot of a container app's template. Name,
// CreatedTime, Active, Fqdn and Template are durable and persisted with the app;
// the remaining fields are derived at read time from the parent app's
// scale/ingress and are never stored (json:"-"), so a snapshot cannot capture a
// stale computed value.
type Revision struct {
	Name        string `json:"name"`
	CreatedTime string `json:"createdTime"`
	Active      bool   `json:"active"`
	Fqdn        string `json:"fqdn,omitempty"`
	Template    Template

	TrafficWeight     int32  `json:"-"`
	Replicas          int32  `json:"-"`
	ProvisioningState string `json:"-"`
	RunningState      string `json:"-"`
	HealthState       string `json:"-"`
}
