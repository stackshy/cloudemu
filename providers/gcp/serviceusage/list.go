package serviceusage

import (
	"context"
	"encoding/base64"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/serviceusage/catalog"
	"github.com/stackshy/cloudemu/v2/services/serviceusage/driver"
)

// ListServices returns a page of the public services in name order.
func (m *Mock) ListServices(ctx context.Context, in driver.ListServicesInput) (*driver.ServicePage, error) {
	state, err := stateFilter(in.Filter)
	if err != nil {
		return nil, err
	}

	size := in.PageSize

	switch {
	case size < 0 || size > driver.MaxPageSize:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "page size must be between 0 and %d, got %d", driver.MaxPageSize, size)
	case size == 0:
		size = driver.DefaultPageSize
	}

	last, err := base64.RawURLEncoding.DecodeString(in.PageToken)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid page token %q", in.PageToken)
	}

	id, number, err := m.project(ctx, in.Project)
	if err != nil {
		return nil, err
	}

	return m.page(id, number, state, string(last), size), nil
}

// page returns up to size services after last, only those in state unless it is
// empty.
func (m *Mock) page(project, number, state, last string, size int) *driver.ServicePage {
	page := &driver.ServicePage{}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for i := catalog.After(last); i < catalog.Len(); i++ {
		s := m.service(project, number, catalog.At(i))
		if state != "" && s.State != state {
			continue
		}

		if len(page.Services) == size {
			page.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(page.Services[size-1].Name))
			break
		}

		page.Services = append(page.Services, s)
	}

	return page
}

// stateFilter returns the state a list filter selects, or "" for every state.
func stateFilter(filter string) (string, error) {
	switch filter {
	case "":
		return "", nil
	case "state:" + driver.StateEnabled:
		return driver.StateEnabled, nil
	case "state:" + driver.StateDisabled:
		return driver.StateDisabled, nil
	}

	return "", cerrors.Newf(cerrors.InvalidArgument,
		"invalid filter %q: the allowed filters are state:ENABLED and state:DISABLED", filter)
}
