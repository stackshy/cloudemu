package bedrockagentruntime

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestTransformQuery(t *testing.T) {
	m := New(config.NewOptions())

	queries, err := m.TransformQuery(t.Context(), "TEXT_TO_SQL", "how many", "arn:aws:bedrock:us-east-1:123456789012:knowledge-base/KB")
	if err != nil || len(queries) != 1 {
		t.Fatalf("queries = %v, err = %v, want one query", queries, err)
	}

	// The mode is checked before the text.
	if _, err := m.TransformQuery(t.Context(), "SPEECH", "", ""); !cerrors.IsInvalidArgument(err) || !strings.Contains(err.Error(), "SPEECH") {
		t.Fatalf("unknown mode: err = %v, want InvalidArgument for the mode", err)
	}
}
