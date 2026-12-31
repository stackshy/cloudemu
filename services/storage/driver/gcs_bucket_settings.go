package driver

import (
	"context"
	"encoding/json"
)

// GCSBucketSettings is object retention, the default event-based hold and the
// settings a bucket keeps as they were sent.
type GCSBucketSettings interface {
	EnableObjectRetentionGCS(ctx context.Context, bucket string) error
	ObjectRetentionEnabledGCS(ctx context.Context, bucket string) (bool, error)
	SetBucketDefaultHoldGCS(ctx context.Context, bucket string, on bool) error
	SetBucketExtrasGCS(ctx context.Context, bucket string, patch map[string]json.RawMessage) error
	BucketSettingsGCS(ctx context.Context, bucket string) (bool, map[string]json.RawMessage, error)
}

// GCSKeyVerifier checks the hash of a customer-supplied key against the one of an
// object.
type GCSKeyVerifier interface {
	VerifyCustomerKeyGCS(objectSHA256, suppliedSHA256 string) error
}

// GCSServiceAgents names the service account Cloud Storage acts as in a
// project.
type GCSServiceAgents interface {
	ServiceAgentEmail(ctx context.Context, project string) (string, error)
}

// GCSBucketOwner names the project a bucket belongs to.
type GCSBucketOwner interface {
	BucketProject(ctx context.Context, name string) (string, error)
}
