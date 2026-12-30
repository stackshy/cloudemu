package ocierr

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestRequired(t *testing.T) {
	if err := Required("shape", "x"); err != nil {
		t.Errorf("a given field: %v, want nil", err)
	}

	err := RequireCompartment("")
	if cerrors.GetCode(err) != cerrors.InvalidArgument || cerrors.Message(err) != "compartmentId is required" {
		t.Errorf("no compartment: %v, want compartmentId is required", err)
	}
}

func TestCheckCompartment(t *testing.T) {
	ctx := t.Context()

	if err := CheckCompartment(ctx); err != nil {
		t.Errorf("a library call that names none: %v, want nil", err)
	}

	if err := CheckCompartment(scope.WithNamedCompartment(ctx, "c")); err != nil {
		t.Errorf("a named compartment: %v, want nil", err)
	}

	if err := CheckCompartment(scope.WithNamedCompartment(ctx, "")); cerrors.Message(err) != "compartmentId is required" {
		t.Errorf("a request without one: %v, want compartmentId is required", err)
	}
}
