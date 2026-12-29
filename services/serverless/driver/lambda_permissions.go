package driver

import "context"

// LambdaPolicyStatements is an OPTIONAL capability, discovered by type
// assertion: it reads the statements in the resource policy of an AWS Lambda
// function.
type LambdaPolicyStatements interface {
	PolicyStatements(ctx context.Context, functionName, qualifier string) (string, []PermissionStatement, error)
}

// LambdaPermissions is an OPTIONAL capability, discovered by type assertion:
// the resource policy of an AWS Lambda function.
type LambdaPermissions interface {
	AddPermission(ctx context.Context, functionName, qualifier string, stmt PermissionStatement) error
	RemovePermission(ctx context.Context, functionName, qualifier, statementID string) error
	GetPolicy(ctx context.Context, functionName, qualifier string) (string, error)
}

// LambdaLayerPermissions is an OPTIONAL capability, discovered by type
// assertion: the resource policy of an AWS Lambda layer version.
type LambdaLayerPermissions interface {
	AddLayerVersionPermission(
		ctx context.Context, name string, version int, stmt LayerPermissionStatement, revisionID string,
	) (statementJSON, newRevisionID string, err error)
	RemoveLayerVersionPermission(ctx context.Context, name string, version int, statementID, revisionID string) error
	GetLayerVersionPolicy(ctx context.Context, name string, version int) (policy, revisionID string, err error)
}
