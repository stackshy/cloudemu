package resourceexplorer2

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const maxServicePrincipalLen = 1024

// GetAccountLevelServiceConfiguration reports multi-account search as disabled:
// the emulator has no AWS Organizations, so nothing can enable it.
func (*Mock) GetAccountLevelServiceConfiguration(_ context.Context) (*driver.OrgConfiguration, error) {
	return &driver.OrgConfiguration{AWSServiceAccessStatus: "DISABLED"}, nil
}

// GetServiceIndex returns the ARN and type of the Region's index.
func (m *Mock) GetServiceIndex(ctx context.Context) (*driver.Index, error) {
	return m.GetIndex(ctx)
}

// ListServiceIndexes lists the account's indexes in every Region.
func (m *Mock) ListServiceIndexes(
	ctx context.Context, regions []string, page driver.Page,
) (indexes []driver.Index, nextToken string, err error) {
	return m.ListIndexes(ctx, driver.ListIndexesInput{Page: page, Regions: regions})
}

// Service views, managed views and streaming access are created by other AWS
// services on the account's behalf. No emulated service does that, so the lists
// are empty and every lookup is a not-found.

// GetServiceView always reports not found.
func (*Mock) GetServiceView(_ context.Context, arn string) (*driver.View, error) {
	if err := validateARN("ServiceViewArn", arn); err != nil {
		return nil, err
	}

	return nil, notFound("service view not found: %s", arn)
}

// ListServiceViews always returns an empty list.
func (*Mock) ListServiceViews(_ context.Context, page driver.Page) (arns []string, nextToken string, err error) {
	return paginate[string](nil, page, maxViewPage)
}

// GetManagedView always reports not found.
func (*Mock) GetManagedView(_ context.Context, arn string) (*driver.View, error) {
	if err := validateARN("ManagedViewArn", arn); err != nil {
		return nil, err
	}

	return nil, notFound("managed view not found: %s", arn)
}

// ListManagedViews always returns an empty list.
func (*Mock) ListManagedViews(
	_ context.Context, servicePrincipal *string, page driver.Page,
) (arns []string, nextToken string, err error) {
	if err := validateLen("ServicePrincipal", servicePrincipal, maxServicePrincipalLen); err != nil {
		return nil, "", err
	}

	return paginate[string](nil, page, maxViewPage)
}

// ListStreamingAccessForServices always returns an empty list.
func (*Mock) ListStreamingAccessForServices(_ context.Context, page driver.Page) (services []string, nextToken string, err error) {
	return paginate[string](nil, page, maxViewPage)
}
