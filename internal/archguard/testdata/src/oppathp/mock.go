// archguard:path providers/gcp/metastore/metastore.go
package metastore

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/metastore/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

type Mock struct{}

//cloudemu:operation lro
func (*Mock) Create(ctx context.Context) (*driver.Service, *driver.Operation, error) { // want
	return nil, nil, nil
}

// Update changes a service.
//
//cloudemu:operation lro
func (*Mock) Update(ctx context.Context) (opdriver.Operation, error) { // want
	return opdriver.Operation{}, nil
}

// Delete says //cloudemu:operation only in its text.
func (*Mock) Delete(ctx context.Context) (*opdriver.Operation, error) { return nil, nil }

//cloudemu:operation lro
func (*Mock) Export(ctx context.Context) (*driver.Service, error) { return nil, nil }
