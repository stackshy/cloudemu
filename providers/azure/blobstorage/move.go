package blobstorage

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ scope.Mover = (*Mock)(nil)

// Segments of /subscriptions/{sub}/resourceGroups/{rg} and of an account in it,
// split at the slashes.
const (
	partSubscription = 2
	partGroup        = 4
	groupParts       = 5
	partAccount      = 8
	accountParts     = 9
)

// CheckMove accepts a storage account in its own resource group. Account names
// are global, so the target group never holds one of the same name.
//
//cloudemu:nointercept part of a resource move, not a storage operation
func (m *Mock) CheckMove(_ context.Context, mv scope.Move) error {
	_, err := m.accountAt(mv.ResourceID)

	return err
}

// Move re-homes a storage account. Its containers, blobs, keys, queues, tables
// and settings move with it.
//
//cloudemu:nointercept part of a resource move, not a storage operation
func (m *Mock) Move(ctx context.Context, mv scope.Move) error {
	name, err := m.accountAt(mv.ResourceID)
	if err != nil {
		return err
	}

	to := strings.Split(mv.NewRoot, "/")
	if len(to) != groupParts {
		return cerrors.Newf(cerrors.InvalidArgument, "%q is not a resource group id", mv.NewRoot)
	}

	return m.MoveStorageAccount(ctx, name, to[partSubscription], to[partGroup])
}

// accountAt returns the name of the storage account with the ARM id. The names
// are lower-case only, so a re-cased id still names it.
func (m *Mock) accountAt(id string) (string, error) {
	missing := cerrors.Newf(cerrors.NotFound, "storage account %q not found", id)

	parts := strings.Split(strings.ToLower(id), "/")
	if len(parts) != accountParts || parts[6] != "microsoft.storage" || parts[7] != "storageaccounts" {
		return "", missing
	}

	a, ok := m.accounts.Get(parts[partAccount])
	if !ok || !strings.EqualFold(a.ResourceGroup, parts[partGroup]) || !strings.EqualFold(a.Subscription, parts[partSubscription]) {
		return "", missing
	}

	return a.Name, nil
}
