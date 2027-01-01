package driver

import (
	"context"
	"time"
)

// The JSON names of the nested blocks below are the AWS Backup wire names: they
// are stored and returned verbatim.

// Frameworks and report plans are deployed as soon as they are created, and AWS
// Config recording is taken to be on for every control.
const (
	DeploymentCompleted = "COMPLETED"
	FrameworkActive     = "ACTIVE"
)

// ControlInputParameter is a name/value pair of a framework control.
type ControlInputParameter struct {
	ParameterName  string `json:"ParameterName,omitempty"`
	ParameterValue string `json:"ParameterValue,omitempty"`
}

// ControlScope says which resources a framework control evaluates.
type ControlScope struct {
	ComplianceResourceIDs   []string          `json:"ComplianceResourceIds,omitempty"`
	ComplianceResourceTypes []string          `json:"ComplianceResourceTypes,omitempty"`
	Tags                    map[string]string `json:"Tags,omitempty"`
}

// FrameworkControl is one control of a framework.
type FrameworkControl struct {
	ControlName            string                  `json:"ControlName"`
	ControlInputParameters []ControlInputParameter `json:"ControlInputParameters,omitempty"`
	ControlScope           *ControlScope           `json:"ControlScope,omitempty"`
}

// Framework is an audit framework: a named set of controls. Controls are never
// evaluated.
type Framework struct {
	Name             string             `json:"name"`
	Arn              string             `json:"arn"`
	Description      string             `json:"description,omitempty"`
	Controls         []FrameworkControl `json:"controls,omitempty"`
	IdempotencyToken string             `json:"idempotencyToken,omitempty"`
	CreationTime     time.Time          `json:"creationTime"`
	Tags             map[string]string  `json:"tags,omitempty"`

	// The members below are filled in on every read.
	Status           string `json:"-"`
	DeploymentStatus string `json:"-"`
}

// ReportDeliveryChannel says where and in which formats reports are delivered.
type ReportDeliveryChannel struct {
	S3BucketName string   `json:"S3BucketName"`
	S3KeyPrefix  string   `json:"S3KeyPrefix,omitempty"`
	Formats      []string `json:"Formats,omitempty"`
}

// ReportSetting selects the report template and what it covers.
type ReportSetting struct {
	ReportTemplate     string   `json:"ReportTemplate"`
	FrameworkArns      []string `json:"FrameworkArns,omitempty"`
	NumberOfFrameworks int32    `json:"NumberOfFrameworks,omitempty"`
	Accounts           []string `json:"Accounts,omitempty"`
	OrganizationUnits  []string `json:"OrganizationUnits,omitempty"`
	Regions            []string `json:"Regions,omitempty"`
}

// ReportPlan describes a report and where it is delivered. No report job runs.
type ReportPlan struct {
	Name             string                 `json:"name"`
	Arn              string                 `json:"arn"`
	Description      string                 `json:"description,omitempty"`
	DeliveryChannel  *ReportDeliveryChannel `json:"deliveryChannel,omitempty"`
	Setting          *ReportSetting         `json:"setting,omitempty"`
	IdempotencyToken string                 `json:"idempotencyToken,omitempty"`
	CreationTime     time.Time              `json:"creationTime"`
	Tags             map[string]string      `json:"tags,omitempty"`

	// DeploymentStatus is filled in on every read.
	DeploymentStatus string `json:"-"`
}

// UpdateFrameworkInput is the input to UpdateFramework. A nil member keeps the
// current value.
type UpdateFrameworkInput struct {
	Name             string
	Description      *string
	Controls         []FrameworkControl
	IdempotencyToken string
}

// UpdateReportPlanInput is the input to UpdateReportPlan. A nil member keeps the
// current value.
type UpdateReportPlanInput struct {
	Name             string
	Description      *string
	DeliveryChannel  *ReportDeliveryChannel
	Setting          *ReportSetting
	IdempotencyToken string
}

// Audit is the framework and report plan surface of AWS Backup Audit Manager.
type Audit interface {
	CreateFramework(ctx context.Context, in *Framework) (*Framework, error)
	DescribeFramework(ctx context.Context, name string) (*Framework, error)
	UpdateFramework(ctx context.Context, in *UpdateFrameworkInput) (*Framework, error)
	DeleteFramework(ctx context.Context, name string) error
	ListFrameworks(ctx context.Context, page Page) (frameworks []*Framework, nextToken string, err error)

	CreateReportPlan(ctx context.Context, in *ReportPlan) (*ReportPlan, error)
	DescribeReportPlan(ctx context.Context, name string) (*ReportPlan, error)
	UpdateReportPlan(ctx context.Context, in *UpdateReportPlanInput) (*ReportPlan, error)
	DeleteReportPlan(ctx context.Context, name string) error
	ListReportPlans(ctx context.Context, page Page) (plans []*ReportPlan, nextToken string, err error)
}
