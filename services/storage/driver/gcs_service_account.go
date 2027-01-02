package driver

import "context"

// GCSServiceAccount names the Cloud Storage service account of a project.
type GCSServiceAccount interface {
	ServiceAccountEmailGCS(ctx context.Context, projectID string) (string, error)
}
