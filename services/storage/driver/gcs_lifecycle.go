package driver

import "context"

// GCSLifecycle keeps the lifecycle configuration of a bucket as JSON, with the
// conditions LifecycleConfig has no field for.
type GCSLifecycle interface {
	SetLifecycleGCS(ctx context.Context, bucket string, doc []byte) error
	GetLifecycleGCS(ctx context.Context, bucket string) ([]byte, bool, error)
}
