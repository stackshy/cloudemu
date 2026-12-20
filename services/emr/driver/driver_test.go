package driver_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func TestValidationErrorString(t *testing.T) {
	err := &driver.ValidationError{Message: "bad input"}
	if err.Error() != "bad input" {
		t.Fatalf("Error() = %q, want %q", err.Error(), "bad input")
	}
}
