package azure

import (
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestRefuseContainerWrite(t *testing.T) {
	reasons := map[scope.State]string{
		scope.StateDeleting: "ResourceGroupBeingDeleted", scope.StateMoving: "ResourcesBeingMoved",
	}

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
		{http.MethodDelete, scope.StateActive, false},
		{http.MethodPut, scope.StateMoving, true},
		{http.MethodPost, scope.StateMoving, true},
		{http.MethodDelete, scope.StateMoving, true},
		{http.MethodGet, scope.StateMoving, false},
	} {
		err := refuseContainerWrite(operationVerb(tc.method), "rg", tc.state)
		if (err != nil) != tc.refused {
			t.Errorf("%s into a group in state %s = %v, want refused %v", tc.method, tc.state, err, tc.refused)
		}

		if err != nil && cerrors.ReasonOf(err) != reasons[tc.state] {
			t.Errorf("reason = %q, want %q", cerrors.ReasonOf(err), reasons[tc.state])
		}
	}
}
