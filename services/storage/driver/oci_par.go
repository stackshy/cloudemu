package driver

import "context"

// OCIPreauthenticatedRequests are links that give access without credentials.
type OCIPreauthenticatedRequests interface {
	CreatePAR(ctx context.Context, bucket string, spec OCIPARSpec) (*OCIPreauthenticatedRequest, error)
	GetPAR(ctx context.Context, bucket, parID string) (*OCIPreauthenticatedRequest, error)
	ListPARs(ctx context.Context, bucket, objectNamePrefix string) ([]OCIPreauthenticatedRequest, error)
	DeletePAR(ctx context.Context, bucket, parID string) error
	ResolvePAR(ctx context.Context, token string) (*OCIPreauthenticatedRequest, error)
	PARAllows(par *OCIPreauthenticatedRequest, access, object string) bool
	PARAllowsListing(par *OCIPreauthenticatedRequest) bool
}
