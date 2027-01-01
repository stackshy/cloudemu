package gcperr

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestMissingID(t *testing.T) {
	for collection, want := range map[string]string{
		"workflows":              "workflowId is required",
		"certificateAuthorities": "certificateAuthorityId is required",
	} {
		err := MissingID(collection)
		if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != ReasonInvalidArgument || cerrors.Message(err) != want {
			t.Errorf("%s: %v (reason %q), want %q", collection, err, cerrors.ReasonOf(err), want)
		}
	}
}
