package drivertest

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Refusal is a call a provider refuses with InvalidArgument, and the reason and
// message it answers.
type Refusal struct {
	Name    string
	Call    func() error
	Reason  string
	Message string
}

// RunRefusals checks that every call of rows is refused as it says.
func RunRefusals(t *testing.T, rows []Refusal) {
	t.Helper()

	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			err := row.Call()
			if !cerrors.IsInvalidArgument(err) || cerrors.ReasonOf(err) != row.Reason || cerrors.Message(err) != row.Message {
				t.Errorf("err = %v (reason %q), want InvalidArgument %q (reason %q)", err, cerrors.ReasonOf(err), row.Message, row.Reason)
			}
		})
	}
}
