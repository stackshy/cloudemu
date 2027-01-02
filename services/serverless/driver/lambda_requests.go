package driver

import "context"

// LambdaRequests is the optional AWS capability that checks Lambda requests
// whose rules do not hold for the functions of the other clouds.
type LambdaRequests interface {
	// CheckNewFunction checks the fields of a CreateFunction request.
	CheckNewFunction(ctx context.Context, f *LambdaFunction) error
	// CheckFunctionUpdate checks the fields an UpdateFunctionConfiguration
	// request sets. The empty ones stay as they are.
	CheckFunctionUpdate(ctx context.Context, f *LambdaFunction) error
	// CheckCodeLocation checks the S3 object a request takes its code from.
	CheckCodeLocation(ctx context.Context, bucket, key string) error
	// UpdateFunctionCode deploys a new package. Without architectures the
	// function keeps the ones it has.
	UpdateFunctionCode(ctx context.Context, name string, code []byte, architectures []string) (*FunctionInfo, error)
	// GetFunctionVersion returns a published version or $LATEST.
	GetFunctionVersion(ctx context.Context, name, version string) (*FunctionVersion, error)
	// GetPermission returns the JSON of one statement of the policy GetPolicy
	// returns.
	GetPermission(ctx context.Context, name, qualifier, statementID string) (string, error)
}

// LambdaFunction holds the fields of a Lambda function that have rules of
// their own.
type LambdaFunction struct {
	Name             string
	PackageType      string
	Runtime          string
	Handler          string
	Role             string
	Environment      map[string]string
	Architectures    []string
	EphemeralStorage *EphemeralStorage
}
