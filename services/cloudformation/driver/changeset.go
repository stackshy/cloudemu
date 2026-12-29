package driver

import "time"

// ChangeTarget is the part of a resource a change detail touches. The value
// fields are filled only when a caller asks for property values.
type ChangeTarget struct {
	Attribute          string
	Name               string
	RequiresRecreation string

	BeforeValue         string
	AfterValue          string
	AttributeChangeType string
}

// ChangeDetail is one reason a resource changes.
type ChangeDetail struct {
	Target        ChangeTarget
	Evaluation    string
	ChangeSource  string
	CausingEntity string
}

// ResourceChange is what executing a change set does to one resource.
type ResourceChange struct {
	Action       string
	LogicalID    string
	PhysicalID   string
	ResourceType string
	Replacement  string
	PolicyAction string
	Scope        []string
	Details      []ChangeDetail
	// BeforeContext and AfterContext hold the resource's properties as JSON.
	// They are returned only when a caller asks for property values.
	BeforeContext string
	AfterContext  string
}

// ChangeSet is a stored change set as DescribeChangeSet and ListChangeSets
// report it.
type ChangeSet struct {
	ID               string
	Name             string
	StackID          string
	StackName        string
	Type             string
	Description      string
	Status           string
	StatusReason     string
	ExecutionStatus  string
	CreationTime     time.Time
	Parameters       []Parameter
	Tags             map[string]string
	Capabilities     []string
	NotificationARNs []string
	OnStackFailure   string
	Changes          []ResourceChange
	// NextToken is set on a DescribeChangeSet page that has more changes.
	NextToken string `json:"-"`
}

// CreateChangeSetInput is the request to create a change set. ChangeSetType
// defaults to UPDATE.
type CreateChangeSetInput struct {
	StackName           string
	ChangeSetName       string
	ChangeSetType       string
	Description         string
	TemplateBody        string
	TemplateURL         string
	UsePreviousTemplate bool
	Parameters          []Parameter
	Tags                map[string]string
	Capabilities        []string
	NotificationARNs    []string
	OnStackFailure      string
	// ClientToken makes a retry of the same request return the change set it
	// made instead of failing on the duplicate name.
	ClientToken string
}

// DescribeChangeSetInput names a change set by ARN, or by name within
// StackName.
type DescribeChangeSetInput struct {
	ChangeSetName         string
	StackName             string
	NextToken             string
	IncludePropertyValues bool
}

// ListChangeSetsInput is the request to list a stack's change sets.
type ListChangeSetsInput struct {
	StackName string
	NextToken string
}

// ChangeSetList is one page of change set summaries. The summaries carry no
// Changes.
type ChangeSetList struct {
	Summaries []ChangeSet
	NextToken string
}

// ExecuteChangeSetInput is the request to execute a change set.
// DisableRollback is nil when the request leaves it out.
type ExecuteChangeSetInput struct {
	ChangeSetName   string
	StackName       string
	DisableRollback *bool
	// RetainExceptOnCreate deletes the resources the execution created when
	// it rolls back, even those whose DeletionPolicy is Retain.
	RetainExceptOnCreate *bool
	// ClientRequestToken makes a retry of an execution that already started
	// succeed without running it again.
	ClientRequestToken string
}

// DeleteChangeSetInput is the request to delete a change set.
type DeleteChangeSetInput struct {
	ChangeSetName string
	StackName     string
}
