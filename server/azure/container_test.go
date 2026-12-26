package azure

import (
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestWriteIntoDeleting(t *testing.T) {
	for _, tc := range []struct {
		method  string
		state   scope.State
		refused bool
	}{
		{http.MethodPut, scope.StateDeleting, true},
		{http.MethodPatch, scope.StateDeleting, true},
		{http.MethodPost, scope.StateDeleting, true},
		{http.MethodGet, scope.StateDeleting, false},
		{http.MethodHead, scope.StateDeleting, false},
		{http.MethodDelete, scope.StateDeleting, false},
		{http.MethodPut, scope.StateActive, false},
	} {
		err := writeIntoDeleting(tc.method, "rg", tc.state)
		if (err != nil) != tc.refused {
			t.Errorf("%s into a group in state %s = %v, want refused %v", tc.method, tc.state, err, tc.refused)
		}

		if err != nil && cerrors.ReasonOf(err) != "ResourceGroupBeingDeleted" {
			t.Errorf("reason = %q, want ResourceGroupBeingDeleted", cerrors.ReasonOf(err))
		}
	}
}
