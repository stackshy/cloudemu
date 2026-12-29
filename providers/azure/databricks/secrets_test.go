package databricks

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

// secretObjects is a scope per add, with a secret and an ACL in it.
func secretObjects() workspaceObjects {
	return workspaceObjects{
		lines: 3,
		add: func(ctx context.Context, m *Mock, ws string, n int) error {
			scope := fmt.Sprintf("s%d", n)
			if err := m.CreateSecretScope(ctx, ws, driver.SecretScope{Name: scope}); err != nil {
				return err
			}

			if err := m.PutSecret(ctx, ws, scope, "k", "v"); err != nil {
				return err
			}

			return m.PutSecretACL(ctx, ws, scope, driver.SecretACL{Principal: "p", Permission: "READ"})
		},
		read: func(ctx context.Context, m *Mock, ws string) ([]string, error) {
			scopes, err := m.ListSecretScopes(ctx, ws)
			out := each(scopes)

			for _, sc := range scopes {
				secrets, _ := m.ListSecrets(ctx, ws, sc.Name)
				acls, _ := m.ListSecretACLs(ctx, ws, sc.Name)
				out = append(append(out, each(secrets)...), each(acls)...)
			}

			return out, err
		},
	}
}

func TestSecretsPerWorkspace(t *testing.T) { checkWorkspaceObjects(t, secretObjects()) }

func TestSecretsConcurrent(t *testing.T) { checkConcurrentObjects(t, secretObjects()) }

func TestSecretLifecycle(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.UnixMilli(1000))
	m := New(config.NewOptions(config.WithClock(clock)))

	requireNoError(t, m.CreateSecretScope(ctx, "", driver.SecretScope{Name: "s"}))
	requireNoError(t, m.PutSecret(ctx, "", "s", "b", "1"))
	requireNoError(t, m.PutSecret(ctx, "", "s", "a", "2"))
	clock.Advance(time.Second)
	requireNoError(t, m.PutSecret(ctx, "", "s", "b", "3"))

	value, err := m.GetSecret(ctx, "", "s", "b")
	requireNoError(t, err)
	assertEqual(t, "3", value)

	list, err := m.ListSecrets(ctx, "", "s")
	requireNoError(t, err)
	assertEqual(t, "[{a 1000} {b 2000}]", fmt.Sprint(list))

	requireNoError(t, m.PutSecretACL(ctx, "", "s", driver.SecretACL{Principal: "p", Permission: "READ"}))
	requireNoError(t, m.PutSecretACL(ctx, "", "s", driver.SecretACL{Principal: "p", Permission: "MANAGE"}))

	acl, err := m.GetSecretACL(ctx, "", "s", "p")
	requireNoError(t, err)
	assertEqual(t, "MANAGE", acl.Permission)

	requireNoError(t, m.DeleteSecretACL(ctx, "", "s", "p"))
	requireNoError(t, m.DeleteSecret(ctx, "", "s", "b"))
	requireNoError(t, m.DeleteSecretScope(ctx, "", "s"))

	scopes, err := m.ListSecretScopes(ctx, "")
	requireNoError(t, err)
	assertEqual(t, 0, len(scopes))
}

func TestSecretErrors(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.CreateSecretScope(ctx, "", driver.SecretScope{Name: "s"}))

	get := func(_ any, err error) error { return err }

	for name, tc := range map[string]struct {
		err  error
		want errors.Code
	}{
		"scope without a name":     {m.CreateSecretScope(ctx, "", driver.SecretScope{}), errors.InvalidArgument},
		"scope twice":              {m.CreateSecretScope(ctx, "", driver.SecretScope{Name: "s"}), errors.AlreadyExists},
		"delete an unknown scope":  {m.DeleteSecretScope(ctx, "", "x"), errors.NotFound},
		"secret without a key":     {m.PutSecret(ctx, "", "s", "", "v"), errors.InvalidArgument},
		"secret in unknown scope":  {m.PutSecret(ctx, "", "x", "k", "v"), errors.NotFound},
		"get an unknown secret":    {get(m.GetSecret(ctx, "", "s", "k")), errors.NotFound},
		"get in an unknown scope":  {get(m.GetSecret(ctx, "", "x", "k")), errors.NotFound},
		"list an unknown scope":    {get(m.ListSecrets(ctx, "", "x")), errors.NotFound},
		"delete an unknown secret": {m.DeleteSecret(ctx, "", "s", "k"), errors.NotFound},
		"acl without a principal":  {m.PutSecretACL(ctx, "", "s", driver.SecretACL{}), errors.InvalidArgument},
		"get an unknown acl":       {get(m.GetSecretACL(ctx, "", "s", "p")), errors.NotFound},
		"acl of an unknown scope":  {get(m.GetSecretACL(ctx, "", "x", "p")), errors.NotFound},
		"acls of an unknown scope": {get(m.ListSecretACLs(ctx, "", "x")), errors.NotFound},
		"delete an unknown acl":    {m.DeleteSecretACL(ctx, "", "s", "p"), errors.NotFound},
		"unknown workspace":        {m.DeleteSecretScope(ctx, "1", "s"), errors.NotFound},
	} {
		t.Run(name, func(t *testing.T) { assertEqual(t, tc.want, errors.GetCode(tc.err)) })
	}
}
