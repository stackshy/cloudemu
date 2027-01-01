package efs

import (
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
)

func TestExceptionForKindsOverrideCanonicalClass(t *testing.T) {
	tests := []struct {
		name   string
		kind   string
		err    error
		status int
		typ    string
	}{
		{"validation", driver.KindValidation, cerrors.New(cerrors.InvalidArgument, "x"), http.StatusBadRequest, "ValidationException"},
		{"validation any class", driver.KindValidation, cerrors.New(cerrors.AlreadyExists, "x"), http.StatusBadRequest, "ValidationException"},
		{"conflict already exists", driver.KindConflict, cerrors.New(cerrors.AlreadyExists, "x"), http.StatusConflict, "ConflictException"},
		{"conflict failed precondition", driver.KindConflict, cerrors.New(cerrors.FailedPrecondition, "x"), http.StatusConflict, "ConflictException"},
		{"replication kind unchanged", driver.KindReplication, cerrors.New(cerrors.AlreadyExists, "x"), http.StatusConflict, "ReplicationAlreadyExists"},
	}

	for _, tc := range tests {
		e := errorTable().With(kindErrors(tc.kind)).Resolve(tc.err)
		if e.Status != tc.status || e.Type != tc.typ {
			t.Errorf("%s: got %d %s, want %d %s", tc.name, e.Status, e.Type, tc.status, tc.typ)
		}
	}
}
