package logging_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m := newMock(t)
	ctx := t.Context()

	_, group := m.CreateGroup(ctx, driver.OCILogGroupSpec{DisplayName: "a"})
	_, moveLog := m.MoveLog(ctx, "g", "l", "")

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"log group without a compartment", group, "compartmentId is required"},
		{"move of a log group to nowhere", m.MoveGroup(ctx, "g", ""), "compartmentId is required"},
		{"move of a log to nowhere", moveLog, "targetLogGroupId is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}
