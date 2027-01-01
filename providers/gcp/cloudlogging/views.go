package cloudlogging

import (
	"context"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const (
	allLogsViewID = "_AllLogs"
	defaultViewID = "_Default"
)

var viewNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_\-]{0,99}$`)

func viewKey(parent, location, bucket, name string) string {
	return bucketKey(parent, location, bucket) + "/" + name
}

// systemViews are the views a bucket has from creation.
func systemViews(bucket string) []driver.LogView {
	views := []driver.LogView{{Name: allLogsViewID}}

	if bucket == defaultBucketID {
		views = append(views, driver.LogView{
			Name: defaultViewID,
			Filter: `NOT LOG_ID("cloudaudit.googleapis.com/data_access") AND ` +
				`NOT LOG_ID("externalaudit.googleapis.com/data_access")`,
		})
	}

	return views
}

func isSystemView(bucket, name string) bool {
	return slices.ContainsFunc(systemViews(bucket), func(v driver.LogView) bool { return v.Name == name })
}

// ensureViews checks the bucket exists and provisions its system views.
func (m *Mock) ensureViews(parent, location, bucket string) error {
	m.ensureDefaultBuckets(parent, location)

	b, ok := m.buckets.Get(bucketKey(parent, location, bucket))
	if !ok {
		return errors.Newf(errors.NotFound, "Bucket %s does not exist", bucket)
	}

	for _, v := range systemViews(bucket) {
		v.CreatedAt, v.UpdatedAt = b.CreatedAt, b.CreatedAt
		m.views.SetIfAbsent(viewKey(parent, location, bucket, v.Name), &v)
	}

	return nil
}

// checkViewFilter allows only the documented view filter form: an AND of
// optionally negated SOURCE(), LOG_ID() and resource.type restrictions.
func checkViewFilter(filter string) error {
	n, err := parseFilter(filter)
	if err != nil {
		return err
	}

	terms := []node{n}
	if and, ok := n.(andNode); ok {
		terms = and
	}

	for _, t := range terms {
		if neg, ok := t.(notNode); ok {
			t = neg.n
		}

		if !viewTerm(t) {
			return errors.Newf(errors.InvalidArgument,
				"Invalid view filter %q: only SOURCE(), LOG_ID() and resource.type joined by AND are allowed.", filter)
		}
	}

	return nil
}

func viewTerm(n node) bool {
	switch t := n.(type) {
	case nil:
		return true
	case funcNode:
		return t.name == fnSource || t.name == fnLogID
	case compareNode:
		return t.op == opEqual && slices.Equal(t.path, []string{fieldResource, fieldType})
	default:
		return false
	}
}

func viewNotFound(name string) error {
	return errors.Newf(errors.NotFound, "View %s does not exist", name)
}

// CreateView adds a view to a bucket.
func (m *Mock) CreateView(
	_ context.Context, project, location, bucket string, view *driver.LogView,
) (*driver.LogView, error) {
	if err := m.ensureViews(project, location, bucket); err != nil {
		return nil, err
	}

	if !viewNamePattern.MatchString(view.Name) {
		return nil, errors.Newf(errors.InvalidArgument, "Invalid view id: %q", view.Name)
	}

	if err := checkViewFilter(view.Filter); err != nil {
		return nil, err
	}

	stored := *view
	stored.CreatedAt = m.opts.Clock.Now().UTC()
	stored.UpdatedAt = stored.CreatedAt

	if !m.views.SetIfAbsent(viewKey(project, location, bucket, view.Name), &stored) {
		return nil, errors.Newf(errors.AlreadyExists, "View %s already exists.", view.Name)
	}

	result := stored

	return &result, nil
}

func (m *Mock) getView(parent, location, bucket, name string) (*driver.LogView, error) {
	if err := m.ensureViews(parent, location, bucket); err != nil {
		return nil, err
	}

	v, ok := m.views.Get(viewKey(parent, location, bucket, name))
	if !ok {
		return nil, viewNotFound(name)
	}

	result := *v

	return &result, nil
}

// GetView returns a view.
func (m *Mock) GetView(_ context.Context, project, location, bucket, name string) (*driver.LogView, error) {
	return m.getView(project, location, bucket, name)
}

// ListViews lists a bucket's views in name order.
func (m *Mock) ListViews(_ context.Context, project, location, bucket string) ([]driver.LogView, error) {
	if err := m.ensureViews(project, location, bucket); err != nil {
		return nil, err
	}

	return sorted(m.views, viewKey(project, location, bucket, ""), deref[driver.LogView]), nil
}

// UpdateView changes the description and filter named by mask, or both without one.
func (m *Mock) UpdateView(
	_ context.Context, project, location, bucket, name string, view *driver.LogView, mask []string,
) (*driver.LogView, error) {
	current, err := m.getView(project, location, bucket, name)
	if err != nil {
		return nil, err
	}

	named := func(field string) bool { return len(mask) == 0 || slices.Contains(mask, field) }

	if named("filter") {
		if isSystemView(bucket, name) {
			return nil, errors.Newf(errors.FailedPrecondition, "The filter of view %s cannot be changed.", name)
		}

		if err := checkViewFilter(view.Filter); err != nil {
			return nil, err
		}

		current.Filter = view.Filter
	}

	if named("description") {
		current.Description = view.Description
	}

	current.UpdatedAt = m.opts.Clock.Now().UTC()
	stored := *current
	m.views.Set(viewKey(project, location, bucket, name), &stored)

	return current, nil
}

// DeleteView removes a user view.
func (m *Mock) DeleteView(_ context.Context, project, location, bucket, name string) error {
	if err := m.ensureViews(project, location, bucket); err != nil {
		return err
	}

	if isSystemView(bucket, name) {
		return errors.Newf(errors.FailedPrecondition, "View %s cannot be deleted.", name)
	}

	if !m.views.Delete(viewKey(project, location, bucket, name)) {
		return viewNotFound(name)
	}

	return nil
}
