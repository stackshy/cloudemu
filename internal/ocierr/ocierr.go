// Package ocierr builds the errors several OCI services share.
package ocierr

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Required refuses a request whose field has no value.
func Required(field, value string) error {
	if value == "" {
		return cerrors.New(cerrors.InvalidArgument, field+" is required")
	}

	return nil
}

// RequireCompartment refuses a create or a move that names no compartment.
func RequireCompartment(id string) error { return Required("compartmentId", id) }

// CheckCompartment refuses a create whose caller had to name a compartment on
// ctx and did not. Library calls name none and use the default compartment.
func CheckCompartment(ctx context.Context) error {
	if scope.CompartmentMissing(ctx) {
		return RequireCompartment("")
	}

	return nil
}
