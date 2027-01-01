package driver

import (
	"context"
	"time"
)

// The types a Pub/Sub schema definition may have.
const (
	PubSubSchemaAvro     = "AVRO"
	PubSubSchemaProtobuf = "PROTOCOL_BUFFER"
)

// PubSubSchemaDefinition is the body of a schema revision.
type PubSubSchemaDefinition struct {
	Type       string
	Definition string
}

// PubSubSchema is a GCP Pub/Sub schema at one of its revisions.
type PubSubSchema struct {
	Project            string
	Name               string
	Type               string
	Definition         string
	RevisionID         string
	RevisionCreateTime time.Time
}

// PubSubSchemaMessage is a message to check against a named or inline schema.
type PubSubSchemaMessage struct {
	Name     string
	Schema   *PubSubSchemaDefinition
	Message  string // base64
	Encoding string
}

// PubSubSchemas is the GCP Pub/Sub schema surface. Names are looked up in the
// request's project.
type PubSubSchemas interface {
	// ValidateSchema reports why a definition is not acceptable.
	ValidateSchema(ctx context.Context, def PubSubSchemaDefinition) error
	// ValidateSchemaMessage reports whether msg conforms to a named or inline schema.
	ValidateSchemaMessage(ctx context.Context, msg *PubSubSchemaMessage) error
	CreateSchema(ctx context.Context, name string, def PubSubSchemaDefinition) (*PubSubSchema, error)
	// GetSchema returns the current revision, or the one a name such as
	// "orders@1a2b3c4d" names.
	GetSchema(ctx context.Context, name string) (*PubSubSchema, error)
	ListSchemas(ctx context.Context) ([]PubSubSchema, error)
	// CommitSchema adds a revision of the same type.
	CommitSchema(ctx context.Context, name string, def PubSubSchemaDefinition) (*PubSubSchema, error)
	// ListSchemaRevisions returns every revision, newest first.
	ListSchemaRevisions(ctx context.Context, name string) ([]PubSubSchema, error)
	// RollbackSchema adds a revision that copies an earlier one.
	RollbackSchema(ctx context.Context, name, revisionID string) (*PubSubSchema, error)
	// DeleteSchemaRevision deletes one revision (named by schema@revisionId or
	// revisionID) and returns the current revision. The only revision of a
	// schema cannot be deleted.
	DeleteSchemaRevision(ctx context.Context, name, revisionID string) (*PubSubSchema, error)
	// RemoveSchemaRevision deletes a revision and returns the deleted one.
	RemoveSchemaRevision(ctx context.Context, name, revisionID string) (*PubSubSchema, error)
	// DeleteSchema deletes a schema. The topics that use it reject messages from
	// then on.
	DeleteSchema(ctx context.Context, name string) error
	GetSchemaIAMPolicy(ctx context.Context, name string) (*PubSubIAMPolicy, error)
	// SetSchemaIAMPolicy replaces the policy under the etag rule of
	// SetTopicIAMPolicy.
	SetSchemaIAMPolicy(ctx context.Context, name string, policy *PubSubIAMPolicy) (*PubSubIAMPolicy, error)
}
