package wire_test

import (
	"errors"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

type entry struct {
	status int
	code   string
}

func baseTable() wire.Table[entry] {
	return wire.Table[entry]{
		Codes: map[cerrors.Code]entry{
			cerrors.NotFound:           {404, "NotFound"},
			cerrors.FailedPrecondition: {409, "Conflict"},
			cerrors.Internal:           {500, "InternalError"},
		},
		Reasons: map[string]entry{
			"ConditionNotMet": {412, "ConditionNotMet"},
		},
	}
}

func TestTableResolve(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want entry
	}{
		{"code entry", cerrors.New(cerrors.NotFound, "x"), entry{404, "NotFound"}},
		{"reason beats code", cerrors.NewReason(cerrors.FailedPrecondition, "ConditionNotMet", "x"), entry{412, "ConditionNotMet"}},
		{"unknown reason falls to code", cerrors.NewReason(cerrors.FailedPrecondition, "Other", "x"), entry{409, "Conflict"}},
		{"unknown code falls to Internal", cerrors.New(cerrors.Aborted, "x"), entry{500, "InternalError"}},
		{"plain error is Internal", errors.New("boom"), entry{500, "InternalError"}},
		{"wrapped error keeps its reason", wrap(cerrors.NewReason(cerrors.NotFound, "ConditionNotMet", "x")), entry{412, "ConditionNotMet"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := baseTable().Resolve(tt.err); got != tt.want {
				t.Fatalf("Resolve(%v) = %+v, want %+v", tt.err, got, tt.want)
			}
		})
	}
}

func TestTableWith(t *testing.T) {
	base := baseTable()
	svc := base.With(wire.Table[entry]{
		Codes:   map[cerrors.Code]entry{cerrors.NotFound: {404, "ResourceNotFound"}},
		Reasons: map[string]entry{"LeaseIdMissing": {412, "LeaseIdMissing"}},
	})

	checks := []struct {
		name  string
		table wire.Table[entry]
		err   error
		want  entry
	}{
		{"override code", svc, cerrors.New(cerrors.NotFound, "x"), entry{404, "ResourceNotFound"}},
		{"added reason", svc, cerrors.NewReason(cerrors.FailedPrecondition, "LeaseIdMissing", "x"), entry{412, "LeaseIdMissing"}},
		{"kept reason", svc, cerrors.NewReason(cerrors.FailedPrecondition, "ConditionNotMet", "x"), entry{412, "ConditionNotMet"}},
		{"kept code", svc, cerrors.New(cerrors.FailedPrecondition, "x"), entry{409, "Conflict"}},
		{"base unchanged", base, cerrors.New(cerrors.NotFound, "x"), entry{404, "NotFound"}},
		{"base has no added reason", base, cerrors.NewReason(cerrors.FailedPrecondition, "LeaseIdMissing", "x"), entry{409, "Conflict"}},
	}

	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if got := c.table.Resolve(c.err); got != c.want {
				t.Fatalf("Resolve(%v) = %+v, want %+v", c.err, got, c.want)
			}
		})
	}
}

type wrapped struct{ err error }

func (w wrapped) Error() string { return "wrapped: " + w.err.Error() }
func (w wrapped) Unwrap() error { return w.err }

func wrap(err error) error { return wrapped{err} }
