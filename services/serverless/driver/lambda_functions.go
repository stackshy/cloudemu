package driver

import "context"

// LambdaAccountSettings is an OPTIONAL capability, discovered by type
// assertion: the limits and usage of an AWS Lambda account.
type LambdaAccountSettings interface {
	GetAccountSettings(ctx context.Context) (*AccountSettings, error)
}

// LambdaTagger is an OPTIONAL capability, discovered by type assertion: the
// tags of an AWS Lambda function.
type LambdaTagger interface {
	TagFunction(ctx context.Context, name string, tags map[string]string) error
	UntagFunction(ctx context.Context, name string, keys []string) error
	ListFunctionTags(ctx context.Context, name string) (map[string]string, error)
}

// LambdaConfigurations is an OPTIONAL capability, discovered by type assertion:
// the settings only AWS Lambda functions have.
type LambdaConfigurations interface {
	SetFunctionAWSConfig(ctx context.Context, name string, cfg AWSFunctionConfig, create bool) error
	GetFunctionAWSConfig(ctx context.Context, name string) (AWSFunctionConfig, error)
}

// LambdaVersionDeleter is an OPTIONAL capability, discovered by type assertion:
// it deletes one published version of an AWS Lambda function.
type LambdaVersionDeleter interface {
	DeleteVersion(ctx context.Context, name, qualifier string) error
}

// LambdaVersionConfigurations is an OPTIONAL capability, discovered by type
// assertion: the settings a published version of an AWS Lambda function froze.
type LambdaVersionConfigurations interface {
	GetVersionAWSConfig(ctx context.Context, name, version string) (AWSFunctionConfig, error)
}

// LambdaWritePublisher is an OPTIONAL capability, discovered by type assertion:
// AWS Lambda publishes a version in one step with the write that asked for it,
// although the function is still Pending.
type LambdaWritePublisher interface {
	PublishVersionOnWrite(ctx context.Context, functionName, description string) (*FunctionVersion, error)
}
