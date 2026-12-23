package servicequotas

import (
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/quota"
)

// templateRegion is the only Region that serves the quota request template.
const templateRegion = "us-east-1"

// regionPattern is the Region pattern of the aws partition in the AWS SDKs. Only
// the shape is checked, so a Region newer than this code is accepted.
var regionPattern = regexp.MustCompile(`^(us|eu|ap|sa|ca|me|af|il|mx)-\w+-\d+$`)

const (
	associated    = "ASSOCIATED"
	disassociated = "DISASSOCIATED"
)

// templateAvailable rejects template calls outside templateRegion. The emulated
// account counts as the management account of an organization with all features
// and Service Quotas access enabled, so nothing else can make them unavailable.
func (h *Handler) templateAvailable() error {
	if h.region == "" || h.region == templateRegion {
		return nil
	}

	return &apiError{
		typ: "TemplatesNotAvailableInRegionException",
		msg: "The Service Quotas template is not available in this AWS Region.",
	}
}

func (h *Handler) associateTemplate(*empty) (any, error) {
	if err := h.templateAvailable(); err != nil {
		return nil, err
	}

	h.reg.AssociateTemplate()

	return empty{}, nil
}

func (h *Handler) disassociateTemplate(*empty) (any, error) {
	if err := h.templateAvailable(); err != nil {
		return nil, err
	}

	if err := h.reg.DisassociateTemplate(); err != nil {
		return nil, as(err, cerrors.FailedPrecondition, "ServiceQuotaTemplateNotInUseException")
	}

	return empty{}, nil
}

func (h *Handler) getTemplateAssociation(*empty) (any, error) {
	if err := h.templateAvailable(); err != nil {
		return nil, err
	}

	if h.reg.TemplateAssociated() {
		return &associationOutput{Status: associated}, nil
	}

	return &associationOutput{Status: disassociated}, nil
}

// checkTemplateKey validates the members that identify a template request.
func (h *Handler) checkTemplateKey(in *templateRequestInput, more ...constraint) error {
	checks := append([]constraint{awsRegion(in.AwsRegion), serviceCode(in.ServiceCode), quotaCode(in.QuotaCode)}, more...)
	if err := validate(checks...); err != nil {
		return err
	}

	return h.templateAvailable()
}

func (h *Handler) putTemplateRequest(in *templateRequestInput) (any, error) {
	if err := h.checkTemplateKey(in, desiredValue(in.DesiredValue)); err != nil {
		return nil, err
	}

	if !regionPattern.MatchString(in.AwsRegion) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "%s is not an AWS Region", in.AwsRegion)
	}

	req, err := h.reg.PutTemplateRequest(in.AwsRegion, in.ServiceCode, in.QuotaCode, *in.DesiredValue)
	if err != nil {
		return nil, as(err, cerrors.ResourceExhausted, "QuotaExceededException")
	}

	return &templateRequestOutput{Request: templateToWire(&req)}, nil
}

func (h *Handler) getTemplateRequest(in *templateRequestInput) (any, error) {
	if err := h.checkTemplateKey(in); err != nil {
		return nil, err
	}

	req, err := h.reg.TemplateRequestFor(in.AwsRegion, in.ServiceCode, in.QuotaCode)
	if err != nil {
		return nil, err
	}

	return &templateRequestOutput{Request: templateToWire(&req)}, nil
}

func (h *Handler) deleteTemplateRequest(in *templateRequestInput) (any, error) {
	if err := h.checkTemplateKey(in); err != nil {
		return nil, err
	}

	if err := h.reg.DeleteTemplateRequest(in.AwsRegion, in.ServiceCode, in.QuotaCode); err != nil {
		return nil, err
	}

	return empty{}, nil
}

func (h *Handler) listTemplateRequests(in *listTemplateRequestsInput) (any, error) {
	if err := validate(optional(awsRegion(in.AwsRegion)), optional(serviceCode(in.ServiceCode)), in.constraint()); err != nil {
		return nil, err
	}

	if err := h.templateAvailable(); err != nil {
		return nil, err
	}

	out, next, err := page(h.reg.TemplateRequests(in.AwsRegion, in.ServiceCode), &in.pageInput, templateToWire)
	if err != nil {
		return nil, err
	}

	return &listTemplateRequestsOutput{Requests: out, NextToken: next}, nil
}

func templateToWire(t *quota.TemplateRequest) templateRequest {
	return templateRequest{
		AwsRegion:    t.Region,
		ServiceCode:  t.ServiceCode,
		ServiceName:  t.ServiceName,
		QuotaCode:    t.QuotaCode,
		QuotaName:    t.QuotaName,
		DesiredValue: t.DesiredValue,
		Unit:         t.Unit,
		GlobalQuota:  t.GlobalQuota,
	}
}
