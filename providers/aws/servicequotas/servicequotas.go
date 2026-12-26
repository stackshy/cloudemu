// Package servicequotas is an in-memory AWS Service Quotas for one region:
// the default quotas of common services, the values applied over them and the
// requests to raise them. It reports quotas and does not enforce them on the
// resources other services create.
package servicequotas

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

var _ driver.ServiceQuotas = (*Mock)(nil)

// Mock is the Service Quotas state of one region.
type Mock struct {
	opts     *config.Options
	defaults map[string]driver.Quota // the built-in quotas, by quotaKey

	mu       sync.RWMutex
	custom   map[string]driver.Quota // quotas set over the built-in ones, by quotaKey
	requests []driver.ChangeRequest  // oldest first; never removed, so the length numbers the next one
}

// New returns a region with the AWS default quotas and no requests.
func New(opts *config.Options) *Mock {
	defaults := map[string]driver.Quota{}

	for _, q := range defaultQuotas() {
		q.Value = q.DefaultValue
		defaults[quotaKey(q.ServiceCode, q.QuotaCode)] = q
	}

	return &Mock{opts: opts, defaults: defaults, custom: map[string]driver.Quota{}}
}

func quotaKey(serviceCode, quotaCode string) string { return serviceCode + "/" + quotaCode }

// SetQuota adds a quota or replaces one. A zero Value applies DefaultValue.
func (m *Mock) SetQuota(q *driver.Quota) {
	stored := *q
	if stored.Value == 0 {
		stored.Value = stored.DefaultValue
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.custom[quotaKey(stored.ServiceCode, stored.QuotaCode)] = stored
}

// SetQuotaValue applies a value to a quota, as AWS does when it approves an
// increase. The quota must be adjustable.
func (m *Mock) SetQuotaValue(serviceCode, quotaCode string, value float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	q, err := m.adjustable(serviceCode, quotaCode)
	if err != nil {
		return err
	}

	q.Value = value
	m.custom[quotaKey(serviceCode, quotaCode)] = q

	return nil
}

// GetServiceQuota returns a quota with the value applied to the account.
func (m *Mock) GetServiceQuota(_ context.Context, serviceCode, quotaCode string) (*driver.Quota, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	q, err := m.quota(serviceCode, quotaCode)
	if err != nil {
		return nil, err
	}

	q.ARN = m.quotaARN(serviceCode, quotaCode)

	return &q, nil
}

// GetAWSDefaultServiceQuota returns a quota with its AWS default value.
func (m *Mock) GetAWSDefaultServiceQuota(ctx context.Context, serviceCode, quotaCode string) (*driver.Quota, error) {
	q, err := m.GetServiceQuota(ctx, serviceCode, quotaCode)
	if err != nil {
		return nil, err
	}

	q.Value = q.DefaultValue

	return q, nil
}

// ListServiceQuotas returns a service's quotas with their applied values,
// ordered by service and quota code, or the quotas of every service when
// serviceCode is empty.
func (m *Mock) ListServiceQuotas(_ context.Context, serviceCode string) ([]driver.Quota, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]driver.Quota, 0, len(m.defaults)+len(m.custom))

	add := func(q driver.Quota) {
		if serviceCode == "" || q.ServiceCode == serviceCode {
			q.ARN = m.quotaARN(q.ServiceCode, q.QuotaCode)
			out = append(out, q)
		}
	}

	for key, q := range m.defaults {
		if _, replaced := m.custom[key]; !replaced {
			add(q)
		}
	}

	for _, q := range m.custom {
		add(q)
	}

	slices.SortFunc(out, func(a, b driver.Quota) int {
		if c := strings.Compare(a.ServiceCode, b.ServiceCode); c != 0 {
			return c
		}

		return strings.Compare(a.QuotaCode, b.QuotaCode)
	})

	return out, nil
}

// ListAWSDefaultServiceQuotas is ListServiceQuotas with the AWS default
// values.
func (m *Mock) ListAWSDefaultServiceQuotas(ctx context.Context, serviceCode string) ([]driver.Quota, error) {
	out, err := m.ListServiceQuotas(ctx, serviceCode)

	for i := range out {
		out[i].Value = out[i].DefaultValue
	}

	return out, err
}

// quota returns the quota in force. The caller holds mu.
func (m *Mock) quota(serviceCode, quotaCode string) (driver.Quota, error) {
	key := quotaKey(serviceCode, quotaCode)

	if q, ok := m.custom[key]; ok {
		return q, nil
	}

	if q, ok := m.defaults[key]; ok {
		return q, nil
	}

	return driver.Quota{}, cerrors.Newf(cerrors.NotFound, "no quota %s for service %s", quotaCode, serviceCode)
}

// adjustable is quota for a quota that can be raised. The caller holds mu.
func (m *Mock) adjustable(serviceCode, quotaCode string) (driver.Quota, error) {
	q, err := m.quota(serviceCode, quotaCode)
	if err == nil && !q.Adjustable {
		err = cerrors.Newf(cerrors.InvalidArgument, "quota %s/%s is not adjustable", serviceCode, quotaCode)
	}

	return q, err
}

func (m *Mock) quotaARN(serviceCode, quotaCode string) string {
	return idgen.AWSARN("servicequotas", m.opts.Region, m.opts.AccountID, quotaKey(serviceCode, quotaCode))
}

// defaultQuotas is a set of well-known AWS quotas with their real codes and
// default values. AWS has thousands; these cover the services an application
// is likely to ask about (EC2, VPC, Lambda, S3, DynamoDB, IAM, KMS).
func defaultQuotas() []driver.Quota {
	return []driver.Quota{
		{
			ServiceCode: "ec2", ServiceName: "Amazon Elastic Compute Cloud (Amazon EC2)",
			QuotaCode: "L-1216C47A", QuotaName: "Running On-Demand Standard (A, C, D, H, I, M, R, T, Z) instances",
			Unit: "None", DefaultValue: 5, Adjustable: true,
		},
		{
			ServiceCode: "ec2", ServiceName: "Amazon Elastic Compute Cloud (Amazon EC2)",
			QuotaCode: "L-0263D0A3", QuotaName: "EC2-VPC Elastic IPs",
			Unit: "None", DefaultValue: 5, Adjustable: true,
		},
		{
			ServiceCode: "vpc", ServiceName: "Amazon Virtual Private Cloud (Amazon VPC)",
			QuotaCode: "L-F678F1CE", QuotaName: "VPCs per Region",
			Unit: "None", DefaultValue: 5, Adjustable: true,
		},
		{
			ServiceCode: "vpc", ServiceName: "Amazon Virtual Private Cloud (Amazon VPC)",
			QuotaCode: "L-407747CB", QuotaName: "Subnets per VPC",
			Unit: "None", DefaultValue: 200, Adjustable: true,
		},
		{
			ServiceCode: "vpc", ServiceName: "Amazon Virtual Private Cloud (Amazon VPC)",
			QuotaCode: "L-E79EC296", QuotaName: "VPC security groups per Region",
			Unit: "None", DefaultValue: 2500, Adjustable: true,
		},
		{
			ServiceCode: "lambda", ServiceName: "AWS Lambda",
			QuotaCode: "L-B99A9384", QuotaName: "Concurrent executions",
			Unit: "None", DefaultValue: 1000, Adjustable: true,
		},
		{
			ServiceCode: "s3", ServiceName: "Amazon Simple Storage Service (Amazon S3)",
			QuotaCode: "L-DC2B2D3D", QuotaName: "General purpose buckets",
			Unit: "None", DefaultValue: 100, Adjustable: true,
		},
		{
			ServiceCode: "dynamodb", ServiceName: "Amazon DynamoDB",
			QuotaCode: "L-F98FE922", QuotaName: "Maximum number of tables",
			Unit: "None", DefaultValue: 2500, Adjustable: true,
		},
		{
			ServiceCode: "iam", ServiceName: "AWS Identity and Access Management (IAM)",
			QuotaCode: "L-FE177D64", QuotaName: "Roles per account",
			Unit: "None", DefaultValue: 1000, Adjustable: true, GlobalQuota: true,
		},
		{
			ServiceCode: "kms", ServiceName: "AWS Key Management Service (AWS KMS)",
			QuotaCode: "L-C2F1777E", QuotaName: "Customer managed keys",
			Unit: "None", DefaultValue: 100000, Adjustable: true,
		},
	}
}
