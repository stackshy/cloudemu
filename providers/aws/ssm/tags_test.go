package ssm_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckTagResourceType(t *testing.T) {
	m := newMock()

	for resourceType, reason := range map[string]string{
		"Parameter": "", "Document": "", "OpsItem": "InvalidResourceId",
		"": "InvalidResourceType", "Bucket": "InvalidResourceType",
	} {
		err := m.CheckTagResourceType(context.Background(), resourceType)
		if (err == nil) != (reason == "") || errors.ReasonOf(err) != reason {
			t.Errorf("type %q: err = %v, want reason %q", resourceType, err, reason)
		}
	}
}
