package driver

// CosmosRolePermission is one permission block of a role definition.
type CosmosRolePermission struct {
	DataActions    []string `json:"dataActions,omitempty"`
	NotDataActions []string `json:"notDataActions,omitempty"`
}

// CosmosRoleDefinition is a Cosmos SQL data-plane role definition.
type CosmosRoleDefinition struct {
	ID               string                 `json:"id"`
	RoleName         string                 `json:"roleName"`
	Type             string                 `json:"type"`
	AssignableScopes []string               `json:"assignableScopes"`
	Permissions      []CosmosRolePermission `json:"permissions"`
}

// CosmosRoleAssignment binds a principal to a role definition at a scope.
type CosmosRoleAssignment struct {
	ID               string `json:"id"`
	RoleDefinitionID string `json:"roleDefinitionId"`
	Scope            string `json:"scope"`
	PrincipalID      string `json:"principalId"`
}
