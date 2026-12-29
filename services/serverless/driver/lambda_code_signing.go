package driver

import "context"

// LambdaCodeSigning is an OPTIONAL capability, discovered by type assertion:
// the code signing configs of AWS Lambda and the functions that use them.
type LambdaCodeSigning interface {
	CreateCodeSigningConfig(ctx context.Context, cfg CodeSigningConfig) (*CodeSigningConfig, error)
	GetCodeSigningConfig(ctx context.Context, arn string) (*CodeSigningConfig, error)
	ListCodeSigningConfigs(ctx context.Context) ([]CodeSigningConfig, error)
	UpdateCodeSigningConfig(ctx context.Context, arn string, upd CodeSigningConfigUpdate) (*CodeSigningConfig, error)
	DeleteCodeSigningConfig(ctx context.Context, arn string) error
	PutFunctionCodeSigningConfig(ctx context.Context, name, arn string) error
	GetFunctionCodeSigningConfig(ctx context.Context, name string) (string, error)
	DeleteFunctionCodeSigningConfig(ctx context.Context, name string) error
	ListFunctionsByCodeSigningConfig(ctx context.Context, arn string) ([]string, error)
}

// LambdaCodeSigningTagger is an OPTIONAL capability, discovered by type
// assertion: the tags of an AWS Lambda code signing config.
type LambdaCodeSigningTagger interface {
	TagCodeSigningConfig(ctx context.Context, arn string, tags map[string]string) error
	UntagCodeSigningConfig(ctx context.Context, arn string, keys []string) error
	ListCodeSigningConfigTags(ctx context.Context, arn string) (map[string]string, error)
}
