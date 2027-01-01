package iam

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestIAMNameValidation(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	create := map[string]func(name string) error{
		"user": func(name string) error {
			_, err := m.CreateUser(ctx, driver.UserConfig{Name: name})
			return err
		},
		"group": func(name string) error {
			_, err := m.CreateGroup(ctx, driver.GroupConfig{Name: name})
			return err
		},
		"role": func(name string) error {
			_, err := m.CreateRole(ctx, driver.RoleConfig{Name: name, AssumeRolePolicyDoc: "{}"})
			return err
		},
	}

	tests := []struct {
		name, kind, value string
		refused           bool
	}{
		{"user bad characters", "user", "bad name!", true},
		{"group bad characters", "group", "bad group!", true},
		{"role bad characters", "role", "bad role!", true},
		{"user trailing newline", "user", "alice\n", true},
		{"user non-ASCII letter", "user", "jos\u00e9", true},
		{"user too long", "user", strings.Repeat("a", 65), true},
		{"role too long", "role", strings.Repeat("a", 65), true},
		{"group too long", "group", strings.Repeat("a", 129), true},
		{"user longest", "user", strings.Repeat("a", 64), false},
		{"role longest", "role", strings.Repeat("a", 64), false},
		{"group longest", "group", strings.Repeat("a", 128), false},
		{"user allowed characters", "user", "Abc123+=,.@-_", false},
		{"group allowed characters", "group", "Abc123+=,.@-_", false},
		{"role allowed characters", "role", "Abc123+=,.@-_", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := create[tc.kind](tc.value)
			if !tc.refused {
				assertError(t, err, false)
				return
			}

			assertError(t, err, true)
			assertEqual(t, errors.InvalidArgument, errors.GetCode(err))
			assertEqual(t, "ValidationError", errors.ReasonOf(err))
		})
	}
}
