package azure

import (
	"context"
	"errors"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/providers/azure/blobstorage"
	"github.com/stackshy/cloudemu/v2/providers/azure/servicebus"
	"github.com/stackshy/cloudemu/v2/providers/azure/tablestorage"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// storageMember is a storage account with its three services: the account and
// its blobs are in one store, its queues and tables in two others.
type storageMember struct {
	*blobstorage.Mock
	queues *servicebus.Mock
	tables *tablestorage.Mock
}

// Purge deletes every storage account in the resource group in with all of its
// data.
func (s storageMember) Purge(ctx context.Context, in scope.Scope) error {
	accounts, err := s.ListStorageAccounts(ctx)
	if err != nil {
		return err
	}

	err = containers.DeleteEach(accounts, func(a *storagedriver.StorageAccountRef) error {
		at := scope.Scope{Subscription: a.Subscription, ResourceGroup: a.ResourceGroup}
		if !at.InResourceGroup(in.Subscription, in.ResourceGroup) {
			return nil
		}

		return s.purgeQueuesAndTables(ctx, a.Name)
	})

	return errors.Join(err, s.Mock.Purge(ctx, in))
}

func (s storageMember) purgeQueuesAndTables(ctx context.Context, account string) error {
	queues, err := s.queues.ListQueues(ctx, "")
	if err != nil {
		return err
	}

	tables, err := s.tables.ListTables(ctx)
	if err != nil {
		return err
	}

	return errors.Join(
		containers.DeleteEach(queues, func(q *mqdriver.QueueInfo) error {
			if !inAccount(q.Name, account) {
				return nil
			}

			return s.queues.DeleteQueue(ctx, q.URL)
		}),
		containers.DeleteEach(tables, func(name *string) error {
			if !inAccount(*name, account) {
				return nil
			}

			return s.tables.DeleteTable(ctx, *name)
		}),
	)
}

// inAccount reports whether a queue or table key belongs to account. The
// default account owns the bare keys.
func inAccount(key, account string) bool {
	owner, _ := storagedriver.SplitAzureContainerKey(key)
	if owner == "" {
		owner = storagedriver.AzureDefaultStorageAccount
	}

	return strings.EqualFold(owner, account)
}
