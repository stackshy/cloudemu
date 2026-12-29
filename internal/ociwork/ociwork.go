// Package ociwork describes the work request an OCI provider records for a
// call real OCI runs asynchronously.
package ociwork

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// What a work request did to a resource, its actionType.
const (
	Created = "CREATED"
	Updated = "UPDATED"
	Deleted = "DELETED"
	Failed  = "FAILED"
)

// Request describes a finished work request of service with a fresh OCID,
// listed in compartmentID. operation is its operationType.
func Request(opts *config.Options, service, compartmentID, operation string, resources ...opdriver.Resource) opdriver.Start {
	s := opdriver.Start{
		Name:      idgen.OCID("workrequest", opts.Realm, opts.OCIRegion()),
		Kind:      opdriver.KindWorkRequest,
		Service:   service,
		Parent:    compartmentID,
		Type:      operation,
		Resources: resources,
	}

	if len(resources) > 0 {
		s.Target = resources[0].ID
	}

	return s
}
