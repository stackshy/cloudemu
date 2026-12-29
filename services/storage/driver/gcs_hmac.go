package driver

import "context"

// GCSHMACKeys is the HMAC keys of the service accounts of a project. Metadata is
// JSON. Only the create returns the secret.
type GCSHMACKeys interface {
	CreateHMACKeyGCS(ctx context.Context, projectID, serviceAccountEmail string) (metadata []byte, secret string, err error)
	ListHMACKeysGCS(ctx context.Context, projectID, serviceAccountEmail string, showDeleted bool) ([]byte, error)
	GetHMACKeyGCS(ctx context.Context, projectID, accessID string) ([]byte, error)
	UpdateHMACKeyStateGCS(ctx context.Context, projectID, accessID, state string) ([]byte, error)
	DeleteHMACKeyGCS(ctx context.Context, projectID, accessID string) error
}
