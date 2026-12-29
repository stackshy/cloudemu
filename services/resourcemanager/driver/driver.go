// Package driver defines the interface and types of Cloud Resource Manager
// (cloudresourcemanager.googleapis.com) projects.
package driver

import (
	"context"
	"time"
)

const (
	// StateActive and StateDeleteRequested are the project lifecycle states.
	StateActive          = "ACTIVE"
	StateDeleteRequested = "DELETE_REQUESTED"

	// DefaultProjectNumber is the number of the provider's own project. GCS
	// reports the same one on its buckets.
	DefaultProjectNumber = "123456789012"
)

// ResourceID names a node of the resource hierarchy: a project, a folder or an
// organization.
type ResourceID struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Project is one project record. Parent is an organization or a folder.
type Project struct {
	ID      string
	Number  string
	Name    string
	Parent  *ResourceID
	Labels  map[string]string
	State   string
	Created time.Time
	Updated time.Time
	Deleted time.Time
}

// OperationService is the Service of the operations of project changes.
const OperationService = "cloudresourcemanager"

// The Kind of a project operation, which is also the prefix of its name.
const (
	OperationV1Create = "pc" // a v1 create, which renders the v1 project
	OperationCreate   = "cp"
	OperationUpdate   = "up"
	OperationDelete   = "dp"
	OperationUndelete = "ud"
	OperationMove     = "mp"
)

// Operation is a completed long-running operation and the project it produced.
type Operation struct {
	Kind    string
	Project *Project
}

// CreateProjectInput is a new project. An empty Name defaults to the ID.
type CreateProjectInput struct {
	ID     string
	Name   string
	Parent *ResourceID
	Labels map[string]string
	// OperationKind is the kind of the operation the create leaves. Empty is
	// OperationCreate.
	OperationKind string
}

// Fields an UpdateProjectInput can name in its Mask.
const (
	FieldDisplayName = "displayName"
	FieldLabels      = "labels"
)

// UpdateProjectInput changes a project. Only non-nil fields are applied.
type UpdateProjectInput struct {
	// ID is the id the caller sent with the change. It can't differ from the
	// id of the project.
	ID     string
	Name   *string
	Labels *map[string]string
	// Mask names the fields to apply; nil applies all. A field outside it is
	// checked but not applied.
	Mask []string
}

// ListProjectsInput selects projects. Every set field must match.
type ListProjectsInput struct {
	Parent *ResourceID
	// Filter is the v1 filter: space-separated key:value terms.
	Filter string
	// ActiveOnly leaves out projects in DELETE_REQUESTED.
	ActiveOnly bool
}

// ResourceManager is the project lifecycle. An id may be a project id or a
// project number, and a project that does not exist is ReasonProjectNotFound.
// Every change leaves an operation, which GetOperation reads.
//
//cloudemu:primary
type ResourceManager interface {
	GetProject(ctx context.Context, id string) (*Project, error)
	// GetAncestry returns the project and the resources above it, bottom up.
	GetAncestry(ctx context.Context, id string) ([]ResourceID, error)
	// CreateProject registers an ACTIVE project. The id stays reserved after
	// deletion.
	CreateProject(ctx context.Context, in *CreateProjectInput) (*Project, error)
	// UpdateProject changes an ACTIVE project.
	UpdateProject(ctx context.Context, id string, in *UpdateProjectInput) (*Project, error)
	// MoveProject puts an ACTIVE project under parent.
	MoveProject(ctx context.Context, id string, parent ResourceID) (*Project, error)
	// DeleteProject moves the project to DELETE_REQUESTED. It is idempotent. A
	// project with a lien is not deleted (ReasonProjectHasLien).
	DeleteProject(ctx context.Context, id string) (*Project, error)
	// UndeleteProject returns a DELETE_REQUESTED project to ACTIVE.
	UndeleteProject(ctx context.Context, id string) (*Project, error)
	// ListProjects returns the created projects in id order.
	ListProjects(ctx context.Context, in *ListProjectsInput) ([]*Project, error)
	// SearchProjects returns the created projects a v3 query matches, in id
	// order.
	SearchProjects(ctx context.Context, query string) ([]*Project, error)

	// CreateLien puts a lien on the project in.Parent names.
	CreateLien(ctx context.Context, in *Lien) (*Lien, error)
	GetLien(ctx context.Context, name string) (*Lien, error)
	// ListLiens returns the liens of the project parent names, oldest first.
	ListLiens(ctx context.Context, parent string) ([]*Lien, error)
	DeleteLien(ctx context.Context, name string) error

	// RecordOperation stores a completed operation that no change above left,
	// and returns its name.
	RecordOperation(ctx context.Context, op Operation) string
	GetOperation(ctx context.Context, name string) (Operation, error)
}
