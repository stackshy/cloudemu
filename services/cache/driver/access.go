package driver

import "context"

// User is an ElastiCache RBAC user. AWS-only.
type User struct {
	ID                   string
	Name                 string
	Engine               string
	AccessString         string
	Status               string
	AuthType             string
	PasswordCount        int
	MinimumEngineVersion string
	ARN                  string
	UserGroupIDs         []string
}

// UserConfig is a CreateUser request.
type UserConfig struct {
	ID               string
	Name             string
	Engine           string
	AccessString     string
	NoPasswordNeeded bool
	Passwords        []string
	AuthType         string
	Tags             map[string]string
}

// UserChange is a ModifyUser request; nil/empty fields are left unchanged.
type UserChange struct {
	ID                 string
	AccessString       *string
	AppendAccessString *string
	NoPasswordNeeded   *bool
	Passwords          []string
	AuthType           string
}

// UserGroup is an ElastiCache RBAC user group. AWS-only.
type UserGroup struct {
	ID                   string
	Engine               string
	Status               string
	UserIDs              []string
	ReplicationGroups    []string
	ServerlessCaches     []string
	MinimumEngineVersion string
	ARN                  string
}

// UserGroupConfig is a CreateUserGroup request.
type UserGroupConfig struct {
	ID      string
	Engine  string
	UserIDs []string
	Tags    map[string]string
}

// UserGroupChange is a ModifyUserGroup request.
type UserGroupChange struct {
	ID          string
	UserIDToAdd []string
	UserIDToRem []string
}

// AccessControl is an OPTIONAL AWS-only capability, discovered by type assertion, for RBAC users and groups.
type AccessControl interface {
	CreateUser(ctx context.Context, cfg *UserConfig) (*User, error)
	DescribeUsers(ctx context.Context, id, engine string) ([]User, error)
	ModifyUser(ctx context.Context, change *UserChange) (*User, error)
	DeleteUser(ctx context.Context, id string) (*User, error)
	CreateUserGroup(ctx context.Context, cfg UserGroupConfig) (*UserGroup, error)
	DescribeUserGroups(ctx context.Context, id string) ([]UserGroup, error)
	ModifyUserGroup(ctx context.Context, change UserGroupChange) (*UserGroup, error)
	DeleteUserGroup(ctx context.Context, id string) (*UserGroup, error)
	ModifyReplicationGroupUserGroups(ctx context.Context, id string, add, remove []string) (*ReplicationGroup, error)
}
