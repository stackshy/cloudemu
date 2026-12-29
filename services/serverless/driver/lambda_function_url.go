package driver

import "context"

// LambdaFunctionURLs is an OPTIONAL capability, discovered by type assertion:
// the function URLs of AWS Lambda.
type LambdaFunctionURLs interface {
	CreateFunctionURLConfig(ctx context.Context, cfg FunctionURLConfig) (*FunctionURLConfig, error)
	GetFunctionURLConfig(ctx context.Context, functionName, qualifier string) (*FunctionURLConfig, error)
	UpdateFunctionURLConfig(ctx context.Context, cfg FunctionURLConfig) (*FunctionURLConfig, error)
	DeleteFunctionURLConfig(ctx context.Context, functionName, qualifier string) error
	ListFunctionURLConfigs(ctx context.Context, functionName string) ([]FunctionURLConfig, error)
}

// LambdaFunctionURLResolver is an OPTIONAL capability, discovered by type
// assertion: it finds the AWS Lambda function behind the host of a function
// URL.
type LambdaFunctionURLResolver interface {
	ResolveFunctionURL(ctx context.Context, host string) (*FunctionURLConfig, error)
	ResolveFunctionURLRequest(ctx context.Context, host string) (*FunctionURLRequest, error)
}
