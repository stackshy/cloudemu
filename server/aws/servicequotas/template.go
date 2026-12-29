package servicequotas

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

func (h *Handler) associateTemplate(ctx context.Context, _ *empty) (any, error) {
	if err := h.sq.AssociateServiceQuotaTemplate(ctx); err != nil {
		return nil, err
	}

	return empty{}, nil
}

func (h *Handler) disassociateTemplate(ctx context.Context, _ *empty) (any, error) {
	if err := h.sq.DisassociateServiceQuotaTemplate(ctx); err != nil {
		return nil, err
	}

	return empty{}, nil
}

func (h *Handler) getTemplateAssociation(ctx context.Context, _ *empty) (any, error) {
	status, err := h.sq.GetAssociationForServiceQuotaTemplate(ctx)
	if err != nil {
		return nil, err
	}

	return &associationOutput{Status: status}, nil
}

func (in *templateRequestInput) key() driver.TemplateKey {
	return driver.TemplateKey{Region: in.AwsRegion, ServiceCode: in.ServiceCode, QuotaCode: in.QuotaCode}
}

func (h *Handler) putTemplateRequest(ctx context.Context, in *templateRequestInput) (any, error) {
	req, err := h.sq.PutServiceQuotaIncreaseRequestIntoTemplate(ctx, &driver.PutTemplateRequestInput{
		TemplateKey: in.key(), DesiredValue: in.DesiredValue,
	})
	if err != nil {
		return nil, err
	}

	return &templateRequestOutput{Request: templateToWire(req)}, nil
}

func (h *Handler) getTemplateRequest(ctx context.Context, in *templateRequestInput) (any, error) {
	req, err := h.sq.GetServiceQuotaIncreaseRequestFromTemplate(ctx, in.key())
	if err != nil {
		return nil, err
	}

	return &templateRequestOutput{Request: templateToWire(req)}, nil
}

func (h *Handler) deleteTemplateRequest(ctx context.Context, in *templateRequestInput) (any, error) {
	if err := h.sq.DeleteServiceQuotaIncreaseRequestFromTemplate(ctx, in.key()); err != nil {
		return nil, err
	}

	return empty{}, nil
}

func (h *Handler) listTemplateRequests(ctx context.Context, in *listTemplateRequestsInput) (any, error) {
	reqs, next, err := h.sq.ListServiceQuotaIncreaseRequestsInTemplate(ctx, &driver.ListTemplateRequestsInput{
		Region: in.AwsRegion, ServiceCode: in.ServiceCode, Page: in.page(),
	})
	if err != nil {
		return nil, err
	}

	return &listTemplateRequestsOutput{Requests: convert(reqs, templateToWire), NextToken: next}, nil
}

func templateToWire(t *driver.TemplateRequest) templateRequest {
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
