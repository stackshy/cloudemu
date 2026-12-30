package driver

import "context"

// AccessKeyUpdater is an OPTIONAL capability, discovered by type assertion: it
// makes an AWS access key Active or Inactive.
type AccessKeyUpdater interface {
	UpdateAccessKey(ctx context.Context, userName, accessKeyID, status string) error
}
