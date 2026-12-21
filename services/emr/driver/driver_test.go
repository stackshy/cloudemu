package driver_test

import (
	"errors"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func TestValidationErrorString(t *testing.T) {
	err := &driver.ValidationError{Message: "bad input"}
	if err.Error() != "bad input" {
		t.Fatalf("Error() = %q, want %q", err.Error(), "bad input")
	}
}

func TestValidationErrorUnwrapsToInvalidArgument(t *testing.T) {
	var err error = &driver.ValidationError{Message: "bad input"}
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("cerrors.IsInvalidArgument(%v) = false, want true", err)
	}

	var verr *driver.ValidationError
	if !errors.As(err, &verr) || verr.Message != "bad input" {
		t.Fatalf("errors.As(*ValidationError) failed: %v", err)
	}
}
