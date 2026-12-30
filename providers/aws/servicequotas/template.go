package servicequotas

import (
	"context"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const (
	// maxTemplateRequests is the number of quotas a request template can hold.
	maxTemplateRequests = 10

	// templateRegion is the only Region that serves the quota request template.
	templateRegion = "us-east-1"
)

// regionPattern is the Region pattern of the aws partition in the AWS SDKs. Only
// the shape is checked, so a Region newer than this code is accepted.
var regionPattern = regexp.MustCompile(`^(us|eu|ap|sa|ca|me|af|il|mx)-\w+-\d+$`)

func templateKey(k driver.TemplateKey) string {
	return k.Region + "/" + quotaKey(k.ServiceCode, k.QuotaCode)
}

// templateAvailable refuses template calls outside templateRegion. The emulated
// account counts as the management account of an organization with all features
// and Service Quotas access enabled, so nothing else can make them unavailable.
func (m *Mock) templateAvailable() error {
	if m.opts.Region == "" || m.opts.Region == templateRegion {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonTemplateRegionNotValid,
		"The Service Quotas template is not available in this AWS Region.")
}

// AssociateServiceQuotaTemplate turns the template on for new accounts.
// Repeating it has no further effect.
func (m *Mock) AssociateServiceQuotaTemplate(context.Context) error {
	if err := m.templateAvailable(); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.templateOn = true

	return nil
}

// DisassociateServiceQuotaTemplate turns the template off and keeps its
// requests.
func (m *Mock) DisassociateServiceQuotaTemplate(context.Context) error {
	if err := m.templateAvailable(); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.templateOn {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonTemplateNotInUse,
			"The quota request template is not associated with your organization.")
	}

	m.templateOn = false

	return nil
}

// GetAssociationForServiceQuotaTemplate reports whether the template is on for
// new accounts.
func (m *Mock) GetAssociationForServiceQuotaTemplate(context.Context) (string, error) {
	if err := m.templateAvailable(); err != nil {
		return "", err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.templateOn {
		return driver.TemplateAssociated, nil
	}

	return driver.TemplateDisassociated, nil
}

// checkTemplateKey checks the members that identify a template request and
// that the template is available.
func (m *Mock) checkTemplateKey(k driver.TemplateKey, more ...constraint) error {
	checks := slices.Concat([]constraint{awsRegion(k.Region), serviceCode(k.ServiceCode), quotaCode(k.QuotaCode)}, more)
	if err := validate(checks...); err != nil {
		return err
	}

	return m.templateAvailable()
}

// PutServiceQuotaIncreaseRequestIntoTemplate adds an increase to the template,
// or replaces the one for the same Region and quota. The template holds at most
// 10 quotas.
func (m *Mock) PutServiceQuotaIncreaseRequestIntoTemplate(
	_ context.Context, in *driver.PutTemplateRequestInput,
) (*driver.TemplateRequest, error) {
	in = orZero(in)

	if err := m.checkTemplateKey(in.TemplateKey, desiredValue(in.DesiredValue)); err != nil {
		return nil, err
	}

	if !regionPattern.MatchString(in.Region) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "%s is not an AWS Region", in.Region)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	q, err := m.adjustable(in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	// New accounts start from the default value.
	if *in.DesiredValue <= q.DefaultValue {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"desired value %v must exceed the default quota value %v", *in.DesiredValue, q.DefaultValue)
	}

	k := templateKey(in.TemplateKey)
	if _, replacing := m.templateRequests[k]; !replacing && len(m.templateRequests) >= maxTemplateRequests {
		return nil, cerrors.Newf(cerrors.ResourceExhausted, "a quota request template can have at most %d quotas", maxTemplateRequests)
	}

	req := driver.TemplateRequest{
		Region: in.Region, ServiceCode: q.ServiceCode, ServiceName: q.ServiceName,
		QuotaCode: q.QuotaCode, QuotaName: q.QuotaName, Unit: q.Unit,
		DesiredValue: *in.DesiredValue, GlobalQuota: q.GlobalQuota,
	}
	m.templateRequests[k] = req

	return &req, nil
}

// GetServiceQuotaIncreaseRequestFromTemplate returns the template's increase
// for a Region and quota.
func (m *Mock) GetServiceQuotaIncreaseRequestFromTemplate(
	_ context.Context, key driver.TemplateKey,
) (*driver.TemplateRequest, error) {
	if err := m.checkTemplateKey(key); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	req, ok := m.templateRequests[templateKey(key)]
	if !ok {
		return nil, templateRequestNotFound(key)
	}

	return &req, nil
}

// DeleteServiceQuotaIncreaseRequestFromTemplate removes an increase from the
// template.
func (m *Mock) DeleteServiceQuotaIncreaseRequestFromTemplate(_ context.Context, key driver.TemplateKey) error {
	if err := m.checkTemplateKey(key); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := templateKey(key)
	if _, ok := m.templateRequests[k]; !ok {
		return templateRequestNotFound(key)
	}

	delete(m.templateRequests, k)

	return nil
}

// ListServiceQuotaIncreaseRequestsInTemplate returns one page of the template's
// increases ordered by Region, service and quota. Empty filters match
// everything.
func (m *Mock) ListServiceQuotaIncreaseRequestsInTemplate(
	_ context.Context, in *driver.ListTemplateRequestsInput,
) (reqs []driver.TemplateRequest, next string, err error) {
	in = orZero(in)

	err = validate(optional(awsRegion(in.Region)), optional(serviceCode(in.ServiceCode)), pageSize(&in.Page))
	if err != nil {
		return nil, "", err
	}

	err = m.templateAvailable()
	if err != nil {
		return nil, "", err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var all []driver.TemplateRequest

	for _, req := range m.templateRequests {
		if (in.Region == "" || req.Region == in.Region) && (in.ServiceCode == "" || req.ServiceCode == in.ServiceCode) {
			all = append(all, req)
		}
	}

	return pageOf(all, func(i int) []string {
		return []string{all[i].Region, all[i].ServiceCode, all[i].QuotaCode}
	}, pagination.Ascending, &in.Page)
}

func templateRequestNotFound(k driver.TemplateKey) error {
	return cerrors.Newf(cerrors.NotFound, "the quota request template has no request for quota %s of service %s in %s",
		k.QuotaCode, k.ServiceCode, k.Region)
}
