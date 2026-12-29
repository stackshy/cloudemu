package driver

import "time"

// Studio is an EMR Studio.
type Studio struct {
	ID      string
	ARN     string
	URL     string
	Created time.Time
	Tags    []Tag

	CreateStudioSettings
}

// CreateStudioSettings are the CreateStudio members DescribeStudio echoes back.
type CreateStudioSettings struct {
	Name                              string   `json:"Name"`
	Description                       string   `json:"Description,omitempty"`
	AuthMode                          string   `json:"AuthMode"`
	VpcID                             string   `json:"VpcId"`
	SubnetIDs                         []string `json:"SubnetIds"`
	ServiceRole                       string   `json:"ServiceRole"`
	UserRole                          string   `json:"UserRole,omitempty"`
	WorkspaceSecurityGroupID          string   `json:"WorkspaceSecurityGroupId"`
	EngineSecurityGroupID             string   `json:"EngineSecurityGroupId"`
	DefaultS3Location                 string   `json:"DefaultS3Location"`
	IdpAuthURL                        string   `json:"IdpAuthUrl,omitempty"`
	IdpRelayStateParameterName        string   `json:"IdpRelayStateParameterName,omitempty"`
	IdcInstanceArn                    string   `json:"IdcInstanceArn,omitempty"`
	IdcUserAssignment                 string   `json:"IdcUserAssignment,omitempty"`
	TrustedIdentityPropagationEnabled *bool    `json:"TrustedIdentityPropagationEnabled,omitempty"`
	EncryptionKeyArn                  string   `json:"EncryptionKeyArn,omitempty"`
}

// CreateStudioInput models CreateStudioInput.
type CreateStudioInput struct {
	CreateStudioSettings

	Tags []TagInput `json:"Tags"`
}

// UpdateStudioInput models UpdateStudioInput. A nil member is left unchanged.
type UpdateStudioInput struct {
	StudioID          string   `json:"StudioId"`
	Name              *string  `json:"Name"`
	Description       *string  `json:"Description"`
	SubnetIDs         []string `json:"SubnetIds"`
	DefaultS3Location *string  `json:"DefaultS3Location"`
	EncryptionKeyArn  *string  `json:"EncryptionKeyArn"`
}

// StudioSessionMapping assigns a user or group to a Studio.
type StudioSessionMapping struct {
	StudioID         string
	IdentityID       string
	IdentityName     string
	IdentityType     string // USER / GROUP
	SessionPolicyArn string
	Created          time.Time
	LastModified     time.Time
}

// StudioSessionMappingInput models the input of every session-mapping
// operation. SessionPolicyArn is read by create and update only.
type StudioSessionMappingInput struct {
	StudioID         string `json:"StudioId"`
	IdentityID       string `json:"IdentityId"`
	IdentityName     string `json:"IdentityName"`
	IdentityType     string `json:"IdentityType"`
	SessionPolicyArn string `json:"SessionPolicyArn"`
}

// StudioSessionMappingFilter carries the ListStudioSessionMappings predicate: the
// mappings of one Studio, or of all when StudioID is empty, optionally of one
// identity type.
type StudioSessionMappingFilter struct {
	StudioID     string
	IdentityType string
	Marker       string
}

// NotebookExecution is one run of a notebook on a cluster.
type NotebookExecution struct {
	ID         string
	ARN        string
	Status     string
	LastReason string
	Start      time.Time
	End        *time.Time
	Tags       []Tag

	NotebookExecutionSettings

	// PhaseDuration is how long the execution dwells in each transient status;
	// zero unless asynchronous settling was enabled when it was started.
	PhaseDuration time.Duration
	// DueAt is when the execution leaves its current transient status.
	DueAt *time.Time
}

// NotebookExecutionSettings are the StartNotebookExecution members
// DescribeNotebookExecution echoes back.
type NotebookExecutionSettings struct {
	EditorID                        string            `json:"EditorId,omitempty"`
	NotebookExecutionName           string            `json:"NotebookExecutionName,omitempty"`
	NotebookParams                  string            `json:"NotebookParams,omitempty"`
	ExecutionEngine                 *ExecutionEngine  `json:"ExecutionEngine,omitempty"`
	NotebookInstanceSecurityGroupID string            `json:"NotebookInstanceSecurityGroupId,omitempty"`
	NotebookS3Location              *S3Location       `json:"NotebookS3Location,omitempty"`
	OutputNotebookS3Location        *S3Location       `json:"OutputNotebookS3Location,omitempty"`
	OutputNotebookFormat            string            `json:"OutputNotebookFormat,omitempty"`
	EnvironmentVariables            map[string]string `json:"EnvironmentVariables,omitempty"`
}

// ExecutionEngine models ExecutionEngineConfig.
type ExecutionEngine struct {
	ID                            string `json:"Id"`
	Type                          string `json:"Type,omitempty"`
	MasterInstanceSecurityGroupID string `json:"MasterInstanceSecurityGroupId,omitempty"`
	ExecutionRoleArn              string `json:"ExecutionRoleArn,omitempty"`
}

// S3Location is a notebook's S3 bucket and key.
type S3Location struct {
	Bucket string `json:"Bucket,omitempty"`
	Key    string `json:"Key,omitempty"`
}

// StartNotebookExecutionInput models StartNotebookExecutionInput.
type StartNotebookExecutionInput struct {
	NotebookExecutionSettings

	RelativePath string     `json:"RelativePath"`
	ServiceRole  string     `json:"ServiceRole"`
	Tags         []TagInput `json:"Tags"`
}

// NotebookExecutionFilter carries the ListNotebookExecutions predicate. A nil
// From means 30 days ago and a nil To means now.
type NotebookExecutionFilter struct {
	EditorID          string
	ExecutionEngineID string
	Status            string
	From              *time.Time
	To                *time.Time
	Marker            string
}
