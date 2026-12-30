package resourceexplorer2

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const maxServicePrincipalLen = 1024

// GetAccountLevelServiceConfiguration reports multi-account search as disabled:
// the emulator has no AWS Organizations, so nothing can enable it.
func (*Mock) GetAccountLevelServiceConfiguration(_ context.Context) (*driver.OrgConfiguration, error) {
	return &driver.OrgConfiguration{AWSServiceAccessStatus: "DISABLED"}, nil
}

// GetServiceIndex returns the index of the region.
func (m *Mock) GetServiceIndex(ctx context.Context) (*driver.Index, error) {
	return m.GetIndex(ctx)
}

// ListServiceIndexes returns one page of the account's indexes in every region.
func (m *Mock) ListServiceIndexes(
	_ context.Context, in driver.ListServiceIndexesInput,
) (indexes []driver.Index, nextToken string, err error) {
	return m.indexPage(&driver.ListIndexesInput{Page: in.Page, Regions: in.Regions})
}

// Service views, managed views and streaming access are created by other AWS
// services on the account's behalf. No emulated service does that, so the lists
// are empty and every lookup is a not-found.

// GetServiceView always reports not found.
func (*Mock) GetServiceView(_ context.Context, arn string) (*driver.View, error) {
	if err := checkARN("ServiceViewArn", arn); err != nil {
		return nil, err
	}

	return nil, cerrors.Newf(cerrors.NotFound, "service view not found: %s", arn)
}

// ListServiceViews always returns an empty list.
func (*Mock) ListServiceViews(_ context.Context, page driver.Page) (arns []string, nextToken string, err error) {
	return paginate[string](nil, page, maxViewPage)
}

// GetManagedView always reports not found.
func (*Mock) GetManagedView(_ context.Context, arn string) (*driver.View, error) {
	if err := checkARN("ManagedViewArn", arn); err != nil {
		return nil, err
	}

	return nil, cerrors.Newf(cerrors.NotFound, "managed view not found: %s", arn)
}

// ListManagedViews always returns an empty list.
func (*Mock) ListManagedViews(
	_ context.Context, in driver.ListManagedViewsInput,
) (arns []string, nextToken string, err error) {
	if err := checkLen("ServicePrincipal", in.ServicePrincipal, maxServicePrincipalLen); err != nil {
		return nil, "", err
	}

	return paginate[string](nil, in.Page, maxViewPage)
}

// ListStreamingAccessForServices always returns an empty list.
func (*Mock) ListStreamingAccessForServices(_ context.Context, page driver.Page) (services []string, nextToken string, err error) {
	return paginate[string](nil, page, maxViewPage)
}
