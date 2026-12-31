package resourceexplorer2

import (
	"context"
	"maps"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

// viewNamePattern is the documented CreateView ViewName constraint.
var viewNamePattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,64}$`)

// maxARNLen is the documented maximum length of an index or view ARN.
const maxARNLen = 1011

// checkARN refuses an ARN of a length no index or view has. param is the
// request parameter that holds it.
func checkARN(param, arn string) error {
	if arn == "" || len(arn) > maxARNLen {
		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonARNLength, "%s must be 1 to %d characters", param, maxARNLen)
	}

	return nil
}

// CreateView saves a view. View names are unique in the region.
func (m *Mock) CreateView(_ context.Context, in driver.ViewInput) (*driver.View, error) {
	if err := validateTags(in.Tags); err != nil {
		return nil, err
	}

	if !viewNamePattern.MatchString(in.Name) {
		return nil, cerrors.New(cerrors.InvalidArgument, "ViewName must match [a-zA-Z0-9-]{1,64}")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, v := range m.views {
		if v.Name == in.Name {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "view already exists: %s", in.Name)
		}
	}

	now := m.clock.Now().UTC()
	v := &driver.View{
		ARN:  idgen.AWSARN(arnService, m.region, m.accountID, "view/"+in.Name+"/"+idgen.UUID()),
		Name: in.Name, QueryString: in.QueryString, Included: slices.Clone(in.Included), Tags: copyTags(in.Tags),
		CreatedAt: now, UpdatedAt: now,
	}
	m.views[v.ARN] = v

	return clonePtr(*v), nil
}

// GetView returns a copy of the view with the given ARN.
func (m *Mock) GetView(_ context.Context, arn string) (*driver.View, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	v, ok := m.views[arn]
	if !ok {
		return nil, viewNotFound(arn)
	}

	return clonePtr(*v), nil
}

// ListViews returns the ARNs of every view, sorted.
func (m *Mock) ListViews(_ context.Context) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return slices.Sorted(maps.Keys(m.views)), nil
}

// UpdateView replaces the view's filter and included properties when given.
func (m *Mock) UpdateView(_ context.Context, arn string, in driver.ViewUpdate) (*driver.View, error) {
	if err := checkARN("ViewArn", arn); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	v, ok := m.views[arn]
	if !ok {
		return nil, viewNotFound(arn)
	}

	if in.QueryString != nil {
		v.QueryString = *in.QueryString
	}

	if in.Included != nil {
		v.Included = slices.Clone(*in.Included)
	}

	v.UpdatedAt = m.clock.Now().UTC()

	return clonePtr(*v), nil
}

// DeleteView removes a view. Deleting the default view leaves the region
// without one until AssociateDefaultView is called again.
func (m *Mock) DeleteView(_ context.Context, arn string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.views[arn]; !ok {
		return viewNotFound(arn)
	}

	m.deleteViewLocked(arn)

	return nil
}

func (m *Mock) deleteViewLocked(arn string) {
	delete(m.views, arn)

	if m.defaultView == arn {
		m.defaultView = ""
	}
}

// GetDefaultView returns the default view's ARN, or "" when there is none.
func (m *Mock) GetDefaultView(_ context.Context) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.defaultView, nil
}

// AssociateDefaultView makes an existing view the region's default.
func (m *Mock) AssociateDefaultView(_ context.Context, arn string) error {
	if err := checkARN("ViewArn", arn); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.views[arn]; !ok {
		return viewNotFound(arn)
	}

	m.defaultView = arn

	return nil
}

// DisassociateDefaultView clears the region's default view.
func (m *Mock) DisassociateDefaultView(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.defaultView = ""

	return nil
}

func viewNotFound(arn string) error {
	return cerrors.Newf(cerrors.NotFound, "view not found: %s", arn)
}
