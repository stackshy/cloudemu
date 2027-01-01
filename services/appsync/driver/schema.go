package driver

import (
	"context"
	"encoding/json"
)

// Schema-creation statuses reported by StartSchemaCreation and
// GetSchemaCreationStatus.
const (
	SchemaProcessing    = "PROCESSING"
	SchemaSuccess       = "SUCCESS"
	SchemaFailed        = "FAILED"
	SchemaNotApplicable = "NOT_APPLICABLE"
)

// Type-definition and introspection output formats.
const (
	FormatSDL  = "SDL"
	FormatJSON = "JSON"
)

// Resolver kinds.
const (
	ResolverUnit     = "UNIT"
	ResolverPipeline = "PIPELINE"
)

// RuntimeAppSyncJS is the only resolver runtime AppSync defines.
const (
	RuntimeAppSyncJS      = "APPSYNC_JS"
	RuntimeVersionAppSync = "1.0.0"
)

// SchemaStatus is the outcome of the latest StartSchemaCreation.
type SchemaStatus struct {
	Status  string
	Details string
}

// Type is one type definition of an API's schema. Definition is in the
// requested Format.
type Type struct {
	Name        string
	ARN         string
	Description string
	Definition  string
	Format      string
}

// Resolver binds a schema field to a data source (UNIT) or a chain of
// functions (PIPELINE). Extra carries cachingConfig, syncConfig, metricsConfig
// and any other field the emulator does not interpret, verbatim.
type Resolver struct {
	APIID                   string
	TypeName                string
	FieldName               string
	ResolverArn             string
	Kind                    string
	DataSourceName          string
	RequestMappingTemplate  string
	ResponseMappingTemplate string
	Code                    string
	RuntimeName             string
	RuntimeVersion          string
	PipelineFunctions       []string
	MaxBatchSize            int32
	Extra                   map[string]json.RawMessage
}

// ResolverInput is the input to CreateResolver and UpdateResolver. Update
// replaces every field, as UpdateResolver does.
type ResolverInput struct {
	APIID                   string
	TypeName                string
	FieldName               string
	Kind                    string
	DataSourceName          string
	RequestMappingTemplate  string
	ResponseMappingTemplate string
	Code                    string
	RuntimeName             string
	RuntimeVersion          string
	PipelineFunctions       []string
	MaxBatchSize            int32
	Extra                   map[string]json.RawMessage
}

// TypeInput is the input to CreateType and UpdateType.
type TypeInput struct {
	APIID      string
	TypeName   string // UpdateType only; identifies the type
	Definition string
	Format     string
}

// SchemaAndResolvers is the GraphQL schema and resolver surface of AppSync.
type SchemaAndResolvers interface {
	StartSchemaCreation(ctx context.Context, apiID string, definition []byte) (status string, err error)
	GetSchemaCreationStatus(ctx context.Context, apiID string) (*SchemaStatus, error)
	GetIntrospectionSchema(ctx context.Context, apiID, format string) ([]byte, error)

	CreateType(ctx context.Context, in *TypeInput) (*Type, error)
	GetType(ctx context.Context, apiID, name, format string) (*Type, error)
	UpdateType(ctx context.Context, in *TypeInput) (*Type, error)
	DeleteType(ctx context.Context, apiID, name string) error
	ListTypes(ctx context.Context, apiID, format string, page Page) (types []Type, nextToken string, err error)

	CreateResolver(ctx context.Context, in *ResolverInput) (*Resolver, error)
	GetResolver(ctx context.Context, apiID, typeName, fieldName string) (*Resolver, error)
	UpdateResolver(ctx context.Context, in *ResolverInput) (*Resolver, error)
	DeleteResolver(ctx context.Context, apiID, typeName, fieldName string) error
	ListResolvers(ctx context.Context, apiID, typeName string, page Page) (resolvers []Resolver, nextToken string, err error)
	ListResolversByFunction(ctx context.Context, apiID, functionID string, page Page) (resolvers []Resolver, nextToken string, err error)
}
