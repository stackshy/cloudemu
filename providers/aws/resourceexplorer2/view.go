package resourceexplorer2

import (
	"context"
	"maps"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	maxViewPage       = 50
	maxBatchViews     = 20
	maxFilterLen      = 2048
	maxClientTokenLen = 2048
	maxScopeLen       = 2048
)

var viewNamePattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,64}$`)

func validateViewName(name string) error {
	if !viewNamePattern.MatchString(name) {
		return validation("ViewName must match [a-zA-Z0-9-]{1,64}")
	}

	return nil
}

func validateIncludedProperties(props []string) error {
	for _, p := range props {
		if p != driver.PropertyTags {
			return validation("IncludedProperties: %q is not a supported property name; use %q", p, driver.PropertyTags)
		}
	}

	return nil
}

func validateLen(field string, v *string, limit int) error {
	if v != nil && (*v == "" || len(*v) > limit) {
		return validation("%s must be 1 to %d characters", field, limit)
	}

	return nil
}

func validateCreateView(in *driver.CreateViewInput) error {
	if err := validateViewName(in.Name); err != nil {
		return err
	}

	if err := validateLen("ClientToken", in.ClientToken, maxClientTokenLen); err != nil {
		return err
	}

	if err := validateLen("Scope", in.Scope, maxScopeLen); err != nil {
		return err
	}

	if err := validateTags(in.Tags); err != nil {
		return err
	}

	if err := validateIncludedProperties(in.IncludedProperties); err != nil {
		return err
	}

	_, err := parseFilterString(in.FilterString)

	return err
}

// CreateView creates a view. Names are unique in the Region; repeating a
// request with the same ClientToken returns the view it created.
func (m *Mock) CreateView(_ context.Context, in driver.CreateViewInput) (*driver.View, error) { //nolint:gocritic // driver contract
	if err := validateCreateView(&in); err != nil {
		return nil, err
	}

	want := driver.View{
		Name: in.Name, Owner: m.opts.AccountID, Scope: "arn:aws:iam::" + m.opts.AccountID + ":root",
		FilterString:       in.FilterString,
		IncludedProperties: slices.Clone(in.IncludedProperties),
		Tags:               maps.Clone(in.Tags),
	}
	if in.Scope != nil {
		want.Scope = *in.Scope
	}

	token := ""
	if in.ClientToken != nil {
		token = *in.ClientToken
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	if prior, err := m.priorView(&want, token); prior != nil || err != nil {
		return prior, err
	}

	rec := m.addView(m.opts.Region, &want)
	rec.ClientToken = token

	out := cloneView(&rec.View)

	return &out, nil
}

// priorView finds the view an earlier CreateView call made, when want repeats
// it, or a conflict when the name or token is taken by a different request. The
// caller holds the lock.
func (m *Mock) priorView(want *driver.View, token string) (*driver.View, error) {
	for _, v := range m.state().Views {
		if token != "" && v.ClientToken == token {
			if !sameRequest(v.Request, want) {
				return nil, conflict("ClientToken was already used with different parameters")
			}

			out := cloneView(&v.View)

			return &out, nil
		}
	}

	if v := m.reg.viewNamed(m.opts.Region, want.Name); v != nil {
		return nil, conflict("a view named %s already exists: %s", want.Name, v.ARN)
	}

	return nil, nil //nolint:nilnil // no prior view and no conflict
}

func sameRequest(a, b *driver.View) bool {
	return a != nil && a.Name == b.Name && a.Scope == b.Scope && a.FilterString == b.FilterString &&
		slices.Equal(a.IncludedProperties, b.IncludedProperties) && maps.Equal(a.Tags, b.Tags)
}

// addView stores a new view in region. The caller holds the write lock.
func (m *Mock) addView(region string, want *driver.View) *viewRecord {
	request := cloneView(want)
	rec := &viewRecord{View: cloneView(want), Request: &request}
	rec.ARN = idgen.AWSARN(serviceName, region, m.opts.AccountID, "view/"+want.Name+"/"+idgen.UUID())
	rec.LastUpdatedAt = m.now()
	m.reg.region(region).Views[rec.ARN] = rec

	return rec
}

func (r *Registry) viewNamed(region, name string) *viewRecord {
	st, ok := r.regions[region]
	if !ok {
		return nil
	}

	for _, v := range st.Views {
		if v.Name == name {
			return v
		}
	}

	return nil
}

// view returns the Region's view with the given ARN. The caller holds the lock.
func (m *Mock) view(arn string) (*viewRecord, error) {
	if v, ok := m.state().Views[arn]; ok {
		return v, nil
	}

	return nil, notFound("view not found: %s", arn)
}

// GetView returns one view.
func (m *Mock) GetView(_ context.Context, arn string) (*driver.View, error) {
	if err := validateARN("ViewArn", arn); err != nil {
		return nil, err
	}

	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	v, err := m.view(arn)
	if err != nil {
		return nil, err
	}

	out := cloneView(&v.View)

	return &out, nil
}

// BatchGetView returns the views that exist and an error entry for each ARN
// that does not.
func (m *Mock) BatchGetView(_ context.Context, arns []string) ([]driver.View, []driver.ViewError, error) {
	if len(arns) == 0 || len(arns) > maxBatchViews {
		return nil, nil, validation("ViewArns must have 1 to %d items", maxBatchViews)
	}

	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	var (
		views  []driver.View
		failed []driver.ViewError
	)

	for _, arn := range arns {
		v, err := m.view(arn)
		if err != nil {
			failed = append(failed, driver.ViewError{ViewARN: arn, Message: "view not found: " + arn})
			continue
		}

		views = append(views, cloneView(&v.View))
	}

	return views, failed, nil
}

// ListViews lists the ARNs of the Region's views.
func (m *Mock) ListViews(_ context.Context, page driver.Page) (arns []string, nextToken string, err error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	return paginate(slices.Sorted(maps.Keys(m.state().Views)), page, maxViewPage)
}

// UpdateView replaces a view's filter or included properties.
func (m *Mock) UpdateView(_ context.Context, in driver.UpdateViewInput) (*driver.View, error) {
	if err := validateARN("ViewArn", in.ARN); err != nil {
		return nil, err
	}

	if in.FilterString != nil {
		if _, err := parseFilterString(*in.FilterString); err != nil {
			return nil, err
		}
	}

	if in.IncludedProperties != nil {
		if err := validateIncludedProperties(*in.IncludedProperties); err != nil {
			return nil, err
		}
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	v, err := m.view(in.ARN)
	if err != nil {
		return nil, err
	}

	if in.FilterString != nil {
		v.FilterString = *in.FilterString
	}

	if in.IncludedProperties != nil {
		v.IncludedProperties = slices.Clone(*in.IncludedProperties)
	}

	v.LastUpdatedAt = m.now()
	out := cloneView(&v.View)

	return &out, nil
}

// DeleteView removes a view. Deleting the default view leaves the Region
// without one.
func (m *Mock) DeleteView(_ context.Context, arn string) error {
	if err := validateARN("ViewArn", arn); err != nil {
		return err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	if _, err := m.view(arn); err != nil {
		return err
	}

	st := m.state()
	delete(st.Views, arn)

	if st.DefaultView == arn {
		st.DefaultView = ""
	}

	return nil
}

// AssociateDefaultView makes a view the Region's default.
func (m *Mock) AssociateDefaultView(_ context.Context, arn string) error {
	if err := validateARN("ViewArn", arn); err != nil {
		return err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	if _, err := m.view(arn); err != nil {
		return err
	}

	m.state().DefaultView = arn

	return nil
}

// DisassociateDefaultView leaves the Region without a default view.
func (m *Mock) DisassociateDefaultView(_ context.Context) error {
	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	m.state().DefaultView = ""

	return nil
}

// GetDefaultView returns the ARN of the Region's default view, or "".
func (m *Mock) GetDefaultView(_ context.Context) (string, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	return m.state().DefaultView, nil
}
