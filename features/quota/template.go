package quota

import (
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// maxTemplateRequests is the number of quotas a request template can hold.
const maxTemplateRequests = 10

// TemplateRequest is one quota increase in the quota request template: the
// increase AWS asks for in Region when an account joins the organization.
type TemplateRequest struct {
	Region       string
	ServiceCode  string
	ServiceName  string
	QuotaCode    string
	QuotaName    string
	Unit         string
	DesiredValue float64
	GlobalQuota  bool
}

// template is the quota request template of the organization.
type template struct {
	associated bool
	requests   map[string]TemplateRequest // keyed by templateKey
}

func templateKey(region, serviceCode, quotaCode string) string {
	return region + "/" + key(serviceCode, quotaCode)
}

// AssociateTemplate turns the template on for new accounts. Repeating it has no
// further effect.
func (r *Registry) AssociateTemplate() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.template.associated = true
}

// DisassociateTemplate turns the template off and keeps its requests. It fails
// with FailedPrecondition when the template is not associated.
func (r *Registry) DisassociateTemplate() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.template.associated {
		return cerrors.New(cerrors.FailedPrecondition, "The quota request template is not associated with your organization.")
	}

	r.template.associated = false

	return nil
}

// TemplateAssociated reports whether the template is on for new accounts.
func (r *Registry) TemplateAssociated() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.template.associated
}

// PutTemplateRequest adds an increase to the template, or replaces the one for
// the same Region and quota. The template holds at most 10 quotas.
func (r *Registry) PutTemplateRequest(region, serviceCode, quotaCode string, desired float64) (TemplateRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	q, ok := r.quotas[key(serviceCode, quotaCode)]
	if !ok {
		return TemplateRequest{}, notFound(serviceCode, quotaCode)
	}

	if !q.Adjustable {
		return TemplateRequest{}, cerrors.Newf(cerrors.InvalidArgument, "quota %s/%s is not adjustable", serviceCode, quotaCode)
	}

	// New accounts start from the default value.
	if desired <= q.DefaultValue {
		return TemplateRequest{}, cerrors.Newf(cerrors.InvalidArgument,
			"desired value %v must exceed the default quota value %v", desired, q.DefaultValue)
	}

	k := templateKey(region, serviceCode, quotaCode)
	if _, replacing := r.template.requests[k]; !replacing && len(r.template.requests) >= maxTemplateRequests {
		return TemplateRequest{}, cerrors.Newf(cerrors.ResourceExhausted,
			"a quota request template can have at most %d quotas", maxTemplateRequests)
	}

	req := TemplateRequest{
		Region: region, ServiceCode: q.ServiceCode, ServiceName: q.ServiceName,
		QuotaCode: q.QuotaCode, QuotaName: q.QuotaName, Unit: q.Unit,
		DesiredValue: desired, GlobalQuota: q.GlobalQuota,
	}
	r.template.requests[k] = req

	return req, nil
}

// TemplateRequestFor returns the template's increase for a Region and quota.
func (r *Registry) TemplateRequestFor(region, serviceCode, quotaCode string) (TemplateRequest, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	req, ok := r.template.requests[templateKey(region, serviceCode, quotaCode)]
	if !ok {
		return TemplateRequest{}, templateRequestNotFound(region, serviceCode, quotaCode)
	}

	return req, nil
}

// DeleteTemplateRequest removes an increase from the template.
func (r *Registry) DeleteTemplateRequest(region, serviceCode, quotaCode string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	k := templateKey(region, serviceCode, quotaCode)
	if _, ok := r.template.requests[k]; !ok {
		return templateRequestNotFound(region, serviceCode, quotaCode)
	}

	delete(r.template.requests, k)

	return nil
}

// TemplateRequests returns the template's increases sorted by Region, service
// and quota. Empty filters match everything.
func (r *Registry) TemplateRequests(region, serviceCode string) []TemplateRequest {
	r.mu.RLock()
	defer r.mu.RUnlock()

	keys := make([]string, 0, len(r.template.requests))

	for k := range r.template.requests {
		req := r.template.requests[k]
		if (region == "" || req.Region == region) && (serviceCode == "" || req.ServiceCode == serviceCode) {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	out := make([]TemplateRequest, 0, len(keys))
	for _, k := range keys {
		out = append(out, r.template.requests[k])
	}

	return out
}

func templateRequestNotFound(region, serviceCode, quotaCode string) error {
	return cerrors.Newf(cerrors.NotFound, "the quota request template has no request for quota %s of service %s in %s",
		quotaCode, serviceCode, region)
}
