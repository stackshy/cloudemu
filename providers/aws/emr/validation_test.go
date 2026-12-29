package emr_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// TestValidationReason: a refused request is an InvalidArgument whose reason is
// EMR's ValidationException, with the message alone as its text.
func TestValidationReason(t *testing.T) {
	_, err := emr.New(&config.Options{}).RunJobFlow(t.Context(), &driver.RunJobFlowInput{})
	if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != driver.ExValidation {
		t.Fatalf("RunJobFlow without a name = %v (reason %q), want InvalidArgument with %s", err, cerrors.ReasonOf(err), driver.ExValidation)
	}

	if cerrors.Message(err) == "" {
		t.Fatal("the error has no message")
	}
}
