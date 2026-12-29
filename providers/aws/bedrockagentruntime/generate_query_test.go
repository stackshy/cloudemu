package bedrockagentruntime

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckQueryTransformationMode(t *testing.T) {
	m := New(config.NewOptions())

	if err := m.CheckQueryTransformationMode(t.Context(), "TEXT_TO_SQL"); err != nil {
		t.Fatal(err)
	}

	if err := m.CheckQueryTransformationMode(t.Context(), "SPEECH"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("unknown mode: err = %v, want InvalidArgument", err)
	}
}
