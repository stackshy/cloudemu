package driver

import (
	"context"
	"encoding/json"
)

// API cache statuses.
const (
	CacheCreating  = "CREATING"
	CacheAvailable = "AVAILABLE"
	CacheModifying = "MODIFYING"
	CacheDeleting  = "DELETING"
)

// Function is a reusable pipeline-resolver step (aws_appsync_function).
type Function struct {
	APIID                   string
	FunctionID              string
	FunctionArn             string
	Name                    string
	Description             string
	DataSourceName          string
	FunctionVersion         string
	RequestMappingTemplate  string
	ResponseMappingTemplate string
	Code                    string
	RuntimeName             string
	RuntimeVersion          string
	MaxBatchSize            int32
	Extra                   map[string]json.RawMessage
}

// FunctionInput is the input to CreateFunction and UpdateFunction. Update
// replaces every field, keeping FunctionID and the ARN.
type FunctionInput struct {
	APIID                   string
	FunctionID              string
	Name                    string
	Description             string
	DataSourceName          string
	FunctionVersion         string
	RequestMappingTemplate  string
	ResponseMappingTemplate string
	Code                    string
	RuntimeName             string
	RuntimeVersion          string
	MaxBatchSize            int32
	Extra                   map[string]json.RawMessage
}

// APICache is the single response cache of a GraphQL API.
type APICache struct {
	APIID                    string
	Type                     string
	TTL                      int64
	APICachingBehavior       string
	TransitEncryptionEnabled bool
	AtRestEncryptionEnabled  bool
	HealthMetricsConfig      string
	Status                   string
}

// APICacheInput is the input to CreateAPICache and UpdateAPICache. Type is
// optional on update.
type APICacheInput struct {
	APIID                    string
	Type                     string
	TTL                      int64
	APICachingBehavior       string
	TransitEncryptionEnabled bool
	AtRestEncryptionEnabled  bool
	HealthMetricsConfig      string
}

// FunctionsAndCache is the pipeline-function and API-cache surface of AppSync.
type FunctionsAndCache interface {
	CreateFunction(ctx context.Context, in *FunctionInput) (*Function, error)
	GetFunction(ctx context.Context, apiID, functionID string) (*Function, error)
	UpdateFunction(ctx context.Context, in *FunctionInput) (*Function, error)
	DeleteFunction(ctx context.Context, apiID, functionID string) error
	ListFunctions(ctx context.Context, apiID string, page Page) (functions []Function, nextToken string, err error)

	CreateAPICache(ctx context.Context, in *APICacheInput) (*APICache, error)
	GetAPICache(ctx context.Context, apiID string) (*APICache, error)
	UpdateAPICache(ctx context.Context, in *APICacheInput) (*APICache, error)
	DeleteAPICache(ctx context.Context, apiID string) error
	FlushAPICache(ctx context.Context, apiID string) error
}
