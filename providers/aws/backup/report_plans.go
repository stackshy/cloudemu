package backup

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

func reportTemplates() []string {
	return []string{
		"RESOURCE_COMPLIANCE_REPORT", "CONTROL_COMPLIANCE_REPORT", "BACKUP_JOB_REPORT", "COPY_JOB_REPORT",
		"RESTORE_JOB_REPORT", "SCAN_JOB_REPORT",
	}
}

func reportFormats() []string { return []string{"CSV", "JSON"} }

func validateReport(channel *driver.ReportDeliveryChannel, setting *driver.ReportSetting) error {
	if channel == nil {
		return missingParam("ReportDeliveryChannel is required")
	}

	if setting == nil {
		return missingParam("ReportSetting is required")
	}

	if err := requireParams("S3BucketName", channel.S3BucketName, "ReportTemplate", setting.ReportTemplate); err != nil {
		return err
	}

	for _, f := range channel.Formats {
		if !slices.Contains(reportFormats(), f) {
			return invalidParam("Invalid report format: %s", f)
		}
	}

	if !slices.Contains(reportTemplates(), setting.ReportTemplate) {
		return invalidParam("Invalid report template: %s", setting.ReportTemplate)
	}

	return nil
}

func copyChannel(in *driver.ReportDeliveryChannel) *driver.ReportDeliveryChannel {
	out := *in
	out.Formats = copyStrings(in.Formats)

	return &out
}

func copyReportSetting(in *driver.ReportSetting) *driver.ReportSetting {
	out := *in
	out.FrameworkArns = copyStrings(in.FrameworkArns)
	out.Accounts = copyStrings(in.Accounts)
	out.OrganizationUnits = copyStrings(in.OrganizationUnits)
	out.Regions = copyStrings(in.Regions)

	return &out
}

func copyReportPlan(p *driver.ReportPlan) *driver.ReportPlan {
	out := *p
	out.DeploymentStatus = driver.DeploymentCompleted
	out.DeliveryChannel = copyChannel(p.DeliveryChannel)
	out.Setting = copyReportSetting(p.Setting)
	out.Tags = copyTags(p.Tags)

	return &out
}

// CreateReportPlan creates a report plan.
func (m *Mock) CreateReportPlan(_ context.Context, in *driver.ReportPlan) (*driver.ReportPlan, error) {
	in = orEmpty(in)

	if err := validateAuditName("ReportPlanName", in.Name); err != nil {
		return nil, err
	}

	if err := validateDescription(in.Description); err != nil {
		return nil, err
	}

	if err := validateReport(in.DeliveryChannel, in.Setting); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing, ok := m.reportPlans.Get(in.Name); ok {
		if in.IdempotencyToken != "" && existing.IdempotencyToken == in.IdempotencyToken {
			return copyReportPlan(&existing), nil
		}

		return nil, alreadyExists("Report plan %s already exists", in.Name)
	}

	p := copyReportPlan(in)
	p.Arn = m.arn(kindReportPlan, in.Name+"-"+idgen.UUID())
	p.CreationTime = m.now()
	m.reportPlans.Set(in.Name, *p)

	return copyReportPlan(p), nil
}

// DescribeReportPlan returns a report plan by name.
func (m *Mock) DescribeReportPlan(_ context.Context, name string) (*driver.ReportPlan, error) {
	p, ok := m.reportPlans.Get(name)
	if !ok {
		return nil, notFound("Report plan %s not found", name)
	}

	return copyReportPlan(&p), nil
}

// UpdateReportPlan replaces the description, delivery channel or setting of a
// report plan.
func (m *Mock) UpdateReportPlan(_ context.Context, in *driver.UpdateReportPlanInput) (*driver.ReportPlan, error) {
	in = orEmpty(in)

	m.mu.Lock()
	defer m.mu.Unlock()

	p, ok := m.reportPlans.Get(in.Name)
	if !ok {
		return nil, notFound("Report plan %s not found", in.Name)
	}

	if in.Description != nil {
		if err := validateDescription(*in.Description); err != nil {
			return nil, err
		}

		p.Description = *in.Description
	}

	if in.DeliveryChannel != nil {
		p.DeliveryChannel = copyChannel(in.DeliveryChannel)
	}

	if in.Setting != nil {
		p.Setting = copyReportSetting(in.Setting)
	}

	if err := validateReport(p.DeliveryChannel, p.Setting); err != nil {
		return nil, err
	}

	m.reportPlans.Set(in.Name, p)

	return copyReportPlan(&p), nil
}

// DeleteReportPlan deletes a report plan by name.
func (m *Mock) DeleteReportPlan(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.reportPlans.Delete(name) {
		return notFound("Report plan %s not found", name)
	}

	return nil
}

// ListReportPlans returns a page of the report plans ordered by name.
func (m *Mock) ListReportPlans(_ context.Context, page driver.Page) (plans []*driver.ReportPlan, nextToken string, err error) {
	return listCopies(m.reportPlans.SortedValues(), copyReportPlan, page)
}
