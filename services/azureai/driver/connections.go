package driver

// AccountConnectionConfig describes a Cognitive Services account or project
// connection to create or replace.
type AccountConnectionConfig struct {
	ResourceGroup               string
	Account                     string
	Project                     string // empty for account-level connections
	Name                        string
	AuthType                    string
	Category                    string
	Target                      string
	Error                       string
	ExpiryTime                  string
	IsSharedToAll               *bool
	Metadata                    map[string]string
	PeRequirement               string
	PeStatus                    string
	SharedUserList              []string
	UseWorkspaceManagedIdentity *bool
	Credentials                 map[string]any
}

// AccountConnectionUpdate carries the mutable fields of a connection PATCH.
// Zero/nil fields are left unchanged.
type AccountConnectionUpdate struct {
	AuthType                    *string
	Category                    *string
	Target                      *string
	Error                       *string
	ExpiryTime                  *string
	IsSharedToAll               *bool
	Metadata                    *map[string]string
	PeRequirement               *string
	PeStatus                    *string
	SharedUserList              *[]string
	UseWorkspaceManagedIdentity *bool
	Credentials                 *map[string]any
}

// AccountConnection is a Microsoft.CognitiveServices/accounts/connections or
// accounts/projects/connections resource.
type AccountConnection struct {
	ID                          string
	Name                        string
	AuthType                    string
	Category                    string
	Target                      string
	Error                       string
	ExpiryTime                  string
	IsSharedToAll               *bool             `json:",omitempty"`
	Metadata                    map[string]string `json:",omitempty"`
	PeRequirement               string
	PeStatus                    string
	SharedUserList              []string       `json:",omitempty"`
	UseWorkspaceManagedIdentity *bool          `json:",omitempty"`
	Credentials                 map[string]any `json:",omitempty"`
	CreatedAt                   string
}

// ConnectionListFilter filters account or project connections on list.
type ConnectionListFilter struct {
	Category   string
	Target     string
	IncludeAll bool
}
