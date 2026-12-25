package arity

import (
	"context"

	sd "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Buckets names the storage driver under another local name.
func (m *Mock) Buckets(ctx context.Context) ([]sd.BucketInfo, error) { return nil, nil }
