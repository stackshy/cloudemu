package arity

import (
	"context"

	driver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

func (m *Mock) Bucket(ctx context.Context, name string) (*driver.BucketInfo, error) { return nil, nil }
