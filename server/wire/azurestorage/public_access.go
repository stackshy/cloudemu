package azurestorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/server/authctx"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// CheckPublicAccess refuses to give a container the public access level when
// the account was set to allow none. It holds only under --enforce-auth, as
// anyone may read a container without it.
func CheckPublicAccess(ctx context.Context, accounts storagedriver.BucketAttributes, account, level string) error {
	if _, ok := authctx.CallerFrom(ctx); !ok || accounts == nil || level == "" {
		return nil
	}

	attrs, err := accounts.BucketAttributes(ctx, account)
	if err != nil {
		return err
	}

	return attrs.CheckPublicAccess(level)
}
