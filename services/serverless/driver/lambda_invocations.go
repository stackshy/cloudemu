package driver

import "context"

// LambdaEventInvokeConfigs is an OPTIONAL capability, discovered by type
// assertion: retries, age limit and destinations of asynchronous AWS Lambda
// calls.
type LambdaEventInvokeConfigs interface {
	PutFunctionEventInvokeConfig(ctx context.Context, cfg EventInvokeConfig) (*EventInvokeConfig, error)
	UpdateFunctionEventInvokeConfig(ctx context.Context, cfg EventInvokeConfig) (*EventInvokeConfig, error)
	GetFunctionEventInvokeConfig(ctx context.Context, functionName, qualifier string) (*EventInvokeConfig, error)
	DeleteFunctionEventInvokeConfig(ctx context.Context, functionName, qualifier string) error
	ListFunctionEventInvokeConfigs(ctx context.Context, functionName string) ([]EventInvokeConfig, error)
}

// LambdaProvisionedConcurrency is an OPTIONAL capability, discovered by type
// assertion: the provisioned concurrency of AWS Lambda versions and aliases.
type LambdaProvisionedConcurrency interface {
	PutFunctionProvisionedConcurrencyConfig(
		ctx context.Context, cfg ProvisionedConcurrencyConfig,
	) (*ProvisionedConcurrencyConfig, error)
	GetFunctionProvisionedConcurrencyConfig(
		ctx context.Context, functionName, qualifier string,
	) (*ProvisionedConcurrencyConfig, error)
	DeleteFunctionProvisionedConcurrencyConfig(ctx context.Context, functionName, qualifier string) error
	ListFunctionProvisionedConcurrencyConfigs(
		ctx context.Context, functionName string,
	) ([]ProvisionedConcurrencyConfig, error)
}
