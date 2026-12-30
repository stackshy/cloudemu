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

// Documented limits of the view operations.
const (
	maxARNLen         = 1011
	maxViewPage       = 50
	maxBatchViews     = 20
	maxFilterLen      = 2048
	maxClientTokenLen = 2048
	maxScopeLen       = 2048
)

// viewNamePattern is the documented CreateView ViewName constraint.
var viewNamePattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,64}$`)

// viewRecord is a stored view. It leaves Owner empty, and Scope when it is the
// account: observeView fills them in.
type viewRecord struct {
	driver.View
	ClientToken string `json:"clientToken,omitempty"`
	// Request is the view as created with ClientToken, to recognize a retry.
	Request *driver.View `json:"request,omitempty"`
}

func checkViewName(name string) error {
	if !viewNamePattern.MatchString(name) {
		return invalid("ViewName must match [a-zA-Z0-9-]{1,64}")
	}

	return nil
}

func checkIncluded(props []string) error {
	for _, p := range props {
		if p != driver.PropertyTags {
			return invalid("IncludedProperties: %q is not a supported property name; use %q", p, driver.PropertyTags)
		}
	}

	return nil
}

func checkViewInput(in *driver.ViewInput, opts *driver.ViewOptions) error {
	if err := validateTags(in.Tags); err != nil {
		return err
	}

	if err := checkViewName(in.Name); err != nil {
		return err
	}

	if err := checkLen("ClientToken", opts.ClientToken, maxClientTokenLen); err != nil {
		return err
	}

	if err := checkLen("Scope", opts.Scope, maxScopeLen); err != nil {
		return err
	}

	if err := checkIncluded(in.Included); err != nil {
		return err
	}

	_, err := parseFilterString(in.QueryString)

	return err
}

// CreateView saves a view. View names are unique in the region; a call with the
// client token of an earlier one returns the view that one created.
func (m *Mock) CreateView(_ context.Context, in driver.ViewInput) (*driver.View, error) {
	var opts driver.ViewOptions
	if in.Options != nil {
		opts = *in.Options
	}

	if err := checkViewInput(&in, &opts); err != nil {
		return nil, err
	}

	want := driver.View{
		Name: in.Name, QueryString: in.QueryString, Included: slices.Clone(in.Included), Tags: copyTags(in.Tags),
	}

	if opts.Scope != nil && *opts.Scope != m.accountScope() {
		want.Scope = *opts.Scope
	}

	token := ""
	if opts.ClientToken != nil {
		token = *opts.ClientToken
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	if prior := m.viewWithToken(token); prior != nil {
		if !sameRequest(prior.Request, &want) {
			return nil, cerrors.New(cerrors.AlreadyExists, "ClientToken was already used with different parameters")
		}

		return m.observeView(prior), nil
	}

	if v := m.reg.viewNamed(m.region, in.Name); v != nil {
		return nil, viewExists(in.Name, v.ARN)
	}

	rec := m.addView(m.region, &want)

	if token != "" {
		rec.ClientToken, rec.Request = token, clonePtr(want)
	}

	return m.observeView(rec), nil
}

// viewWithToken returns the region's view created with token, or nil. An empty
// token finds none. The caller holds the lock.
func (m *Mock) viewWithToken(token string) *viewRecord {
	if token == "" {
		return nil
	}

	for _, v := range m.state().Views {
		if v.ClientToken == token {
			return v
		}
	}

	return nil
}

func sameRequest(a, b *driver.View) bool {
	return a != nil && a.Name == b.Name && a.Scope == b.Scope && a.QueryString == b.QueryString &&
		slices.Equal(a.Included, b.Included) && maps.Equal(a.Tags, b.Tags)
}

func viewExists(name, arn string) error {
	return cerrors.Newf(cerrors.AlreadyExists, "a view named %s already exists: %s", name, arn)
}

// accountScope is the root ARN of the account, the default scope of a view.
func (m *Mock) accountScope() string { return "arn:aws:iam::" + m.accountID + ":root" }

// addView stores a new view in region. The caller holds the write lock.
func (m *Mock) addView(region string, want *driver.View) *viewRecord {
	rec := &viewRecord{View: want.Clone()}
	rec.ARN = idgen.AWSARN(arnService, region, m.accountID, "view/"+want.Name+"/"+idgen.UUID())
	rec.CreatedAt = m.now()
	rec.UpdatedAt = rec.CreatedAt
	m.touch(region).Views[rec.ARN] = rec

	return rec
}

// observeView returns a copy of rec as callers see it.
func (m *Mock) observeView(rec *viewRecord) *driver.View {
	out := clonePtr(rec.View)
	out.Owner = m.accountID

	if out.Scope == "" {
		out.Scope = m.accountScope()
	}

	return out
}

// viewNamed returns the view of that name in region, or nil. The caller holds
// the lock.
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

// view returns the region's view with the given ARN. The caller holds the lock.
func (m *Mock) view(arn string) (*viewRecord, error) {
	if v, ok := m.state().Views[arn]; ok {
		return v, nil
	}

	return nil, cerrors.Newf(cerrors.NotFound, "view not found: %s", arn)
}

// GetView returns a copy of the view with the given ARN.
func (m *Mock) GetView(_ context.Context, arn string) (*driver.View, error) {
	if err := checkARN("ViewArn", arn); err != nil {
		return nil, err
	}

	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	v, err := m.view(arn)
	if err != nil {
		return nil, err
	}

	return m.observeView(v), nil
}

// BatchGetView returns the views that exist and an entry in failed for each ARN
// that names none.
func (m *Mock) BatchGetView(_ context.Context, arns []string) (views []driver.View, failed []driver.ViewError, err error) {
	if len(arns) == 0 || len(arns) > maxBatchViews {
		return nil, nil, invalid("ViewArns must have 1 to %d items", maxBatchViews)
	}

	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	for _, arn := range arns {
		v, err := m.view(arn)
		if err != nil {
			failed = append(failed, driver.ViewError{ViewARN: arn, Message: cerrors.Message(err)})

			continue
		}

		views = append(views, *m.observeView(v))
	}

	return views, failed, nil
}

// ListViews returns the ARNs of every view, sorted.
func (m *Mock) ListViews(_ context.Context) ([]string, error) {
	return m.viewARNs(), nil
}

// ListViewsPage returns one page of ListViews.
func (m *Mock) ListViewsPage(_ context.Context, page driver.Page) (arns []string, nextToken string, err error) {
	return paginate(m.viewARNs(), byName, page, maxViewPage)
}

func (m *Mock) viewARNs() []string {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	return slices.Sorted(maps.Keys(m.state().Views))
}

func checkViewUpdate(arn string, in driver.ViewUpdate) error {
	if err := checkARN("ViewArn", arn); err != nil {
		return err
	}

	if in.QueryString != nil {
		if _, err := parseFilterString(*in.QueryString); err != nil {
			return err
		}
	}

	if in.Included != nil {
		return checkIncluded(*in.Included)
	}

	return nil
}

// UpdateView replaces the view's filter and included properties when given.
func (m *Mock) UpdateView(_ context.Context, arn string, in driver.ViewUpdate) (*driver.View, error) {
	if err := checkViewUpdate(arn, in); err != nil {
		return nil, err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	v, err := m.view(arn)
	if err != nil {
		return nil, err
	}

	if in.QueryString != nil {
		v.QueryString = *in.QueryString
	}

	if in.Included != nil {
		v.Included = slices.Clone(*in.Included)
	}

	v.UpdatedAt = m.now()

	return m.observeView(v), nil
}

// DeleteView removes a view. Deleting the default view leaves the region
// without one until AssociateDefaultView is called again.
func (m *Mock) DeleteView(_ context.Context, arn string) error {
	if err := checkARN("ViewArn", arn); err != nil {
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

// GetDefaultView returns the default view's ARN, or "" when there is none.
func (m *Mock) GetDefaultView(_ context.Context) (string, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	return m.state().DefaultView, nil
}

// AssociateDefaultView makes an existing view the region's default.
func (m *Mock) AssociateDefaultView(_ context.Context, arn string) error {
	if err := checkARN("ViewArn", arn); err != nil {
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

// DisassociateDefaultView clears the region's default view.
func (m *Mock) DisassociateDefaultView(_ context.Context) error {
	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	m.state().DefaultView = ""

	return nil
}
