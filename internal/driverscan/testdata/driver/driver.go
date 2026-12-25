package driver

import "context"

// Bucket stores objects.
// Only the first line is kept.
//
//cloudemu:primary
type Bucket interface {
	reader
	Tagger
	// PutObject stores an object.
	PutObject(ctx context.Context, bucket, key string) error
	internalOnly()
}

type reader interface {
	// GetObject reads an object.
	GetObject(ctx context.Context, bucket, key string) ([]byte, error)
}

// Tagger tags resources.
type Tagger interface {
	// Tag sets tags.
	Tag(ctx context.Context, id string, tags map[string]string) error
}

// Group docs are used when the spec has none.
type (
	Grouped interface {
		Ping(ctx context.Context) error
	}
)
