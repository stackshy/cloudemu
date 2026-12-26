// Package driver defines the contract for AWS Service Quotas (API version
// 2019-06-24): the quotas of each service in one region, and the requests to
// raise them.
//
// Service Quotas is AWS-only: Azure and GCP serve their quotas inside each
// service's own API. Quotas are reported here, not enforced on the resources
// a service creates.
package driver

import (
	"context"
	"time"
)

// Status is where a quota increase request stands.
type Status string

// Statuses of a quota increase request.
const (
	StatusPending    Status = "PENDING"
	StatusCaseOpened Status = "CASE_OPENED"
	StatusApproved   Status = "APPROVED"
	StatusDenied     Status = "DENIED"
)

// ServiceQuotas is the Service Quotas API of one region.
//
//cloudemu:primary
type ServiceQuotas interface {
	// GetServiceQuota returns a quota with the value applied to the account.
	GetServiceQuota(ctx context.Context, serviceCode, quotaCode string) (*Quota, error)
	// GetAWSDefaultServiceQuota returns a quota with its AWS default value.
	GetAWSDefaultServiceQuota(ctx context.Context, serviceCode, quotaCode string) (*Quota, error)
	// ListServiceQuotas returns a service's quotas with their applied values,
	// ordered by code, or the quotas of every service when serviceCode is empty.
	ListServiceQuotas(ctx context.Context, serviceCode string) ([]Quota, error)
	// ListAWSDefaultServiceQuotas is ListServiceQuotas with the AWS default
	// values.
	ListAWSDefaultServiceQuotas(ctx context.Context, serviceCode string) ([]Quota, error)

	// RequestServiceQuotaIncrease records a request to raise a quota. The
	// quota must be adjustable and desired above its applied value, else it is
	// InvalidArgument.
	RequestServiceQuotaIncrease(ctx context.Context, serviceCode, quotaCode string, desired float64) (*ChangeRequest, error)
	// GetRequestedServiceQuotaChange returns one request by its id.
	GetRequestedServiceQuotaChange(ctx context.Context, requestID string) (*ChangeRequest, error)
	// ListRequestedServiceQuotaChangeHistory returns the requests, newest
	// first, of one service and quota; an empty code takes every one.
	ListRequestedServiceQuotaChangeHistory(ctx context.Context, serviceCode, quotaCode string) ([]ChangeRequest, error)
}

// Quota is one limit of a service.
type Quota struct {
	ARN          string  `json:"arn,omitempty"`
	ServiceCode  string  `json:"serviceCode"`
	ServiceName  string  `json:"serviceName"`
	QuotaCode    string  `json:"quotaCode"`
	QuotaName    string  `json:"quotaName"`
	Unit         string  `json:"unit"`
	DefaultValue float64 `json:"defaultValue"`
	Value        float64 `json:"value"` // the applied value; the default until it is raised
	Adjustable   bool    `json:"adjustable"`
	GlobalQuota  bool    `json:"globalQuota"`
}

// ChangeRequest is one request to raise a quota.
type ChangeRequest struct {
	ID           string    `json:"id"`
	QuotaARN     string    `json:"quotaArn"`
	ServiceCode  string    `json:"serviceCode"`
	ServiceName  string    `json:"serviceName"`
	QuotaCode    string    `json:"quotaCode"`
	QuotaName    string    `json:"quotaName"`
	Unit         string    `json:"unit"`
	DesiredValue float64   `json:"desiredValue"`
	Status       Status    `json:"status"`
	GlobalQuota  bool      `json:"globalQuota"`
	Created      time.Time `json:"created"`
	LastUpdated  time.Time `json:"lastUpdated"`
}
