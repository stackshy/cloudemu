package objectstorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// copyObjectWithOperation is the work request of a copy, listed in the
// destination bucket's compartment. OCI names an object bucket/object there.
//
//nolint:gocritic // the parameters are those of the marked driver method
func (m *Mock) copyObjectWithOperation(_ context.Context, spec driver.OCICopySpec) (opdriver.Start, bool) {
	return ociwork.Request(m.opts, "objectstorage", m.Scope(spec.DestinationBucket).Compartment, "COPY_OBJECT",
		opdriver.Resource{
			Type:   "object",
			ID:     spec.DestinationBucket + "/" + spec.DestinationObject,
			Action: ociwork.Created,
		}), true
}
