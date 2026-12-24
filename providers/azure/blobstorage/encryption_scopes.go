package blobstorage

import (
	"context"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Compile-time check that Mock satisfies the optional AzureEncryptionScopes
// capability.
var _ driver.AzureEncryptionScopes = (*Mock)(nil)

// Encryption scope sources and states. See
// https://learn.microsoft.com/en-us/rest/api/storagerp/encryption-scopes/put.
const (
	scopeSourceStorage  = "Microsoft.Storage"
	scopeSourceKeyVault = "Microsoft.KeyVault"
	scopeStateEnabled   = "Enabled"
	scopeStateDisabled  = "Disabled"
)

func scopeKey(account, name string) string {
	return account + "/" + name
}

// PutEncryptionScope creates or replaces an encryption scope. The account must
// exist, the name follows the encryption scope naming rule (the same rule as a
// queue name), and a Key Vault scope needs a key URI.
// https://learn.microsoft.com/en-us/rest/api/storagerp/encryption-scopes/put
func (m *Mock) PutEncryptionScope(
	_ context.Context, account string, in *driver.EncryptionScope,
) (driver.EncryptionScope, bool, error) {
	scope := *in

	if !driver.ValidAzureQueueName(scope.Name) {
		return driver.EncryptionScope{}, false, cerrors.Newf(cerrors.InvalidArgument,
			"encryption scope name %q must be 3-63 lower-case letters, numbers and dashes, "+
				"each dash preceded and followed by a letter or number", scope.Name)
	}

	// accountMu makes the existence check and the write one step, against a
	// concurrent create of the same scope and against the account's delete.
	m.accountMu.Lock()
	defer m.accountMu.Unlock()

	if !m.accounts.Has(account) {
		return driver.EncryptionScope{}, false, cerrors.Newf(cerrors.NotFound, "storage account %q not found", account)
	}

	if err := normalizeScope(&scope); err != nil {
		return driver.EncryptionScope{}, false, err
	}

	now := m.opts.Clock.Now().UTC().Format(blobTimeFormat)
	key := scopeKey(account, scope.Name)

	prev, existed := m.encryptionScopes.Get(key)
	if existed {
		scope.CreationTime = prev.CreationTime
	} else {
		scope.CreationTime = now
	}

	scope.LastModifiedTime = now
	m.encryptionScopes.Set(key, scope)

	return scope, !existed, nil
}

// normalizeScope applies the scope defaults and validates source, state and
// the Key Vault key URI.
func normalizeScope(scope *driver.EncryptionScope) error {
	if scope.Source == "" {
		scope.Source = scopeSourceStorage
	}

	if scope.State == "" {
		scope.State = scopeStateEnabled
	}

	switch scope.Source {
	case scopeSourceStorage:
		scope.KeyURI = ""
	case scopeSourceKeyVault:
		if scope.KeyURI == "" {
			return cerrors.New(cerrors.InvalidArgument, "keyVaultProperties.keyUri is required when source is Microsoft.KeyVault")
		}
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "encryption scope source %q is not Microsoft.Storage or Microsoft.KeyVault", scope.Source)
	}

	if scope.State != scopeStateEnabled && scope.State != scopeStateDisabled {
		return cerrors.Newf(cerrors.InvalidArgument, "encryption scope state %q is not Enabled or Disabled", scope.State)
	}

	return nil
}

// GetEncryptionScope returns one encryption scope.
func (m *Mock) GetEncryptionScope(_ context.Context, account, name string) (driver.EncryptionScope, error) {
	scope, ok := m.encryptionScopes.Get(scopeKey(account, name))
	if !ok {
		return driver.EncryptionScope{}, cerrors.Newf(cerrors.NotFound, "encryption scope %q not found", name)
	}

	return scope, nil
}

// ListEncryptionScopes returns an account's encryption scopes in name order.
func (m *Mock) ListEncryptionScopes(_ context.Context, account string) ([]driver.EncryptionScope, error) {
	prefix := account + "/"

	var out []driver.EncryptionScope

	for key, scope := range m.encryptionScopes.All() {
		if strings.HasPrefix(key, prefix) {
			out = append(out, scope)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// deleteEncryptionScopes drops every scope of a deleted account.
func (m *Mock) deleteEncryptionScopes(account string) {
	prefix := account + "/"

	for _, key := range m.encryptionScopes.Keys() {
		if strings.HasPrefix(key, prefix) {
			m.encryptionScopes.Delete(key)
		}
	}
}
