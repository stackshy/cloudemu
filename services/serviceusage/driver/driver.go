// Package driver defines the Service Usage contract
// (serviceusage.googleapis.com): which Google APIs a project may use. It is
// GCP-only.
package driver

import "context"

// The states of a service in a project.
const (
	StateEnabled  = "ENABLED"
	StateDisabled = "DISABLED"
)

// The limits of the API.
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
	MaxBatchEnable  = 20
	MaxBatchGet     = 30
)

const (
	// OperationService is the Service of a Service Usage operation record.
	OperationService = "serviceusage"

	// OperationPrefix and BatchOperationPrefix start the names of the
	// operations. Other APIs poll at the same path, so the prefix tells whose
	// operation one is.
	OperationPrefix      = "operations/acat.p2-"
	BatchOperationPrefix = "operations/acf.p2-"

	// NoopOperation is the name of the operation of an enable that found every
	// service enabled. No record is kept of it.
	NoopOperation = "operations/noop.DONE_OPERATION"
)

// The Type of an operation record.
const (
	OperationEnable      = "enable"
	OperationDisable     = "disable"
	OperationBatchEnable = "batchEnable"
)

// ReasonServiceNotFound is the reason of an error about services that do not
// exist. Google does not tell them from services the caller may not see. The
// error carries UnknownServices.
const ReasonServiceNotFound = "SERVICE_CONFIG_NOT_FOUND_OR_PERMISSION_DENIED"

// UnknownServices is the detail of a ReasonServiceNotFound error: the names
// that are no service.
type UnknownServices []string

// Service is one API and its state in a project.
type Service struct {
	// Project is the project number.
	Project string `json:"project"`
	// Name is the host name of the API, such as "run.googleapis.com".
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
	State string `json:"state"`
}

// Change is the outcome of enabling or disabling services.
type Change struct {
	Services []Service `json:"services"`
	// Changed is false when every service was in the wanted state already.
	Changed bool `json:"-"`
}

// ListServicesInput selects services of a project.
type ListServicesInput struct {
	Project string
	// Filter is empty, "state:ENABLED" or "state:DISABLED".
	Filter string
	// PageSize is at most MaxPageSize; 0 is DefaultPageSize.
	PageSize  int
	PageToken string
}

// ServicePage is one page of services in name order.
type ServicePage struct {
	Services      []Service
	NextPageToken string
}

// DisableServiceInput names the service to disable.
type DisableServiceInput struct {
	Project string
	Service string
	// CheckIfServiceHasUsage is a CheckIfServiceHasUsage enum value or empty.
	CheckIfServiceHasUsage string
	// DisableDependentServices also disables the services that depend on it.
	DisableDependentServices bool
}

// ServiceUsage keeps the state of every service in every project. A project is
// named by its id or its number.
//
//cloudemu:primary
type ServiceUsage interface {
	GetService(ctx context.Context, project, service string) (*Service, error)
	// BatchGetServices returns the services called names
	// ("projects/{p}/services/{s}"), which must all be of project.
	BatchGetServices(ctx context.Context, project string, names []string) ([]Service, error)
	ListServices(ctx context.Context, in ListServicesInput) (*ServicePage, error)
	// EnableService enables a service. An enabled service is not an error.
	EnableService(ctx context.Context, project, service string) (*Change, error)
	// BatchEnableServices enables every service or, when one is unknown, none.
	BatchEnableServices(ctx context.Context, project string, services []string) (*Change, error)
	// DisableService disables an enabled service.
	DisableService(ctx context.Context, in DisableServiceInput) (*Change, error)
}
