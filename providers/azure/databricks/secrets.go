package databricks

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.Secrets = (*Mock)(nil)

// secretScope is a scope with everything in it.
type secretScope struct {
	Scope   driver.SecretScope
	Secrets map[string]secretValue // by key
	ACLs    map[string]string      // permission by principal
}

type secretValue struct {
	Value       string
	LastUpdated int64
}

// scopeName is the documented form of a secret scope name.
var scopeName = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,128}$`)

func checkScopeName(name string) error {
	if name == "" {
		return errors.New(errors.InvalidArgument, "scope is required")
	}

	if !scopeName.MatchString(name) {
		return errors.Newf(errors.InvalidArgument,
			"scope name %q must have at most 128 alphanumeric characters, dashes, underscores, @ and periods", name)
	}

	return nil
}

// CreateSecretScope creates an empty scope.
func (m *Mock) CreateSecretScope(_ context.Context, workspaceID string, scope driver.SecretScope) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if err := checkScopeName(scope.Name); err != nil {
		return err
	}

	scope.BackendType = cmp.Or(scope.BackendType, driver.SecretScopeDatabricks)
	rec := &secretScope{Scope: scope, Secrets: map[string]secretValue{}, ACLs: map[string]string{}}

	if !m.secretScopes.SetIfAbsent(ws.key(scope.Name), rec) {
		return errors.Newf(errors.AlreadyExists, "scope already exists: %s", scope.Name)
	}

	return nil
}

// DeleteSecretScope deletes a scope with its secrets and ACLs.
func (m *Mock) DeleteSecretScope(_ context.Context, workspaceID, scope string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.secretScopes.Delete(ws.key(scope)) {
		return noSuchScope(scope)
	}

	return nil
}

// ListSecretScopes lists the scopes by name.
func (m *Mock) ListSecretScopes(_ context.Context, workspaceID string) ([]driver.SecretScope, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.SecretScope{}

	rangeWorkspace(m.secretScopes, ws, func(_ string, sc *secretScope) { out = append(out, sc.Scope) })

	return out, nil
}

// PutSecret creates a secret or replaces its value.
func (m *Mock) PutSecret(_ context.Context, workspaceID, scope, key, value string) error {
	if key == "" {
		return errors.New(errors.InvalidArgument, "key is required")
	}

	now := m.opts.Clock.Now().UnixMilli()

	return m.changeSecretScope(workspaceID, scope, func(sc *secretScope) error {
		sc.Secrets[key] = secretValue{Value: value, LastUpdated: now}

		return nil
	})
}

// DeleteSecret deletes a secret.
func (m *Mock) DeleteSecret(_ context.Context, workspaceID, scope, key string) error {
	return m.changeSecretScope(workspaceID, scope, func(sc *secretScope) error {
		if _, ok := sc.Secrets[key]; !ok {
			return errors.Newf(errors.NotFound, "no such secret: %s", key)
		}

		delete(sc.Secrets, key)

		return nil
	})
}

// GetSecret returns the value of a secret.
func (m *Mock) GetSecret(_ context.Context, workspaceID, scope, key string) (string, error) {
	sc, err := m.readSecretScope(workspaceID, scope)
	if err != nil {
		return "", err
	}

	s, ok := sc.Secrets[key]
	if !ok {
		return "", errors.Newf(errors.NotFound, "no such secret: %s", key)
	}

	return s.Value, nil
}

// ListSecrets lists the secrets of a scope by key.
func (m *Mock) ListSecrets(_ context.Context, workspaceID, scope string) ([]driver.SecretMetadata, error) {
	sc, err := m.readSecretScope(workspaceID, scope)
	if err != nil {
		return nil, err
	}

	out := make([]driver.SecretMetadata, 0, len(sc.Secrets))
	for _, k := range slices.Sorted(maps.Keys(sc.Secrets)) {
		out = append(out, driver.SecretMetadata{Key: k, LastUpdated: sc.Secrets[k].LastUpdated})
	}

	return out, nil
}

// PutSecretACL creates the ACL of a principal or replaces its permission.
func (m *Mock) PutSecretACL(_ context.Context, workspaceID, scope string, acl driver.SecretACL) error {
	if acl.Principal == "" {
		return errors.New(errors.InvalidArgument, "principal is required")
	}

	return m.changeSecretScope(workspaceID, scope, func(sc *secretScope) error {
		sc.ACLs[acl.Principal] = acl.Permission

		return nil
	})
}

// DeleteSecretACL deletes the ACL of a principal.
func (m *Mock) DeleteSecretACL(_ context.Context, workspaceID, scope, principal string) error {
	return m.changeSecretScope(workspaceID, scope, func(sc *secretScope) error {
		if _, ok := sc.ACLs[principal]; !ok {
			return errors.Newf(errors.NotFound, "no such acl: %s", principal)
		}

		delete(sc.ACLs, principal)

		return nil
	})
}

// GetSecretACL returns the ACL of a principal.
func (m *Mock) GetSecretACL(_ context.Context, workspaceID, scope, principal string) (*driver.SecretACL, error) {
	sc, err := m.readSecretScope(workspaceID, scope)
	if err != nil {
		return nil, err
	}

	perm, ok := sc.ACLs[principal]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "no such acl: %s", principal)
	}

	return &driver.SecretACL{Principal: principal, Permission: perm}, nil
}

// ListSecretACLs lists the ACLs of a scope by principal.
func (m *Mock) ListSecretACLs(_ context.Context, workspaceID, scope string) ([]driver.SecretACL, error) {
	sc, err := m.readSecretScope(workspaceID, scope)
	if err != nil {
		return nil, err
	}

	out := make([]driver.SecretACL, 0, len(sc.ACLs))
	for _, p := range slices.Sorted(maps.Keys(sc.ACLs)) {
		out = append(out, driver.SecretACL{Principal: p, Permission: sc.ACLs[p]})
	}

	return out, nil
}

// readSecretScope returns a scope to read. Writers replace the record, so its
// maps never change.
func (m *Mock) readSecretScope(workspaceID, scope string) (*secretScope, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	sc, ok := m.secretScopes.Get(ws.key(scope))
	if !ok {
		return nil, noSuchScope(scope)
	}

	return sc, nil
}

// changeSecretScope runs fn on a scope; an error of fn leaves it as it was.
func (m *Mock) changeSecretScope(workspaceID, scope string, fn func(*secretScope) error) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	found, err := m.secretScopes.Mutate(ws.key(scope), func(sc **secretScope) error { return fn(*sc) })
	if !found {
		return noSuchScope(scope)
	}

	return err
}

func noSuchScope(name string) error {
	return errors.Newf(errors.NotFound, "no such scope: %s", name)
}
