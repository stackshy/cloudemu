package arity

import (
	"context"

	driver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Table uses the local name driver for a different package than Bucket.
func (m *Mock) Table(ctx context.Context, cfg driver.TableConfig) error { return nil }
