package driver

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// CosmosAccounts keeps the records of Cosmos DB accounts and checks their names,
// owners and keys. An account is also a table, so CreateTable, DescribeTable and
// DeleteTable are the operations that chaos rules and recorders see.
type CosmosAccounts interface {
	TableAttributes

	SetTableAttributes(table string, attrs AccountAttributes)
	// AccountTables lists the accounts, without the containers that share the
	// driver.
	AccountTables() []string
	// AccountNameExists answers not found for a name no account has.
	AccountNameExists(ctx context.Context, name string) error
	// UpdateTableAttributes changes a record in one step, so that no concurrent
	// change is lost.
	UpdateTableAttributes(
		ctx context.Context, table string, fn func(AccountAttributes) AccountAttributes,
	) (AccountAttributes, error)
	// CheckAccount refuses a name that is no registered account.
	CheckAccount(name string) error
	// CheckAccountName refuses the name of an account another subscription or
	// resource group than in owns. Account names are DNS labels.
	CheckAccountName(ctx context.Context, name string, in scope.Scope) error
	// CheckAccountScope answers not found for an account that is not in in.
	CheckAccountScope(ctx context.Context, name string, in scope.Scope) error
	// RegenerateAccountKey replaces one of the four keys of an account. kind is
	// primary, secondary, primaryReadonly or secondaryReadonly, in any case.
	RegenerateAccountKey(ctx context.Context, name, kind string) error
}
