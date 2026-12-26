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
		status, typ := exceptionFor(tc.kind, tc.err)
		if status != tc.status || typ != tc.typ {
			t.Errorf("%s: got %d %s, want %d %s", tc.name, status, typ, tc.status, tc.typ)
		}
	}
}
