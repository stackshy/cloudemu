// Package objstore holds the narrow S3-facing interfaces providers depend on
// when they read (or write) objects owned by the S3 mock, so each provider
// does not redeclare its own copy.
package objstore

import (
	"context"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Reader reads a single object.
type Reader interface {
	GetObject(ctx context.Context, bucket, key string) (*storagedriver.Object, error)
}

// ReadLister reads and lists objects.
type ReadLister interface {
	Reader
	ListObjects(ctx context.Context, bucket string, opts storagedriver.ListOptions) (*storagedriver.ListResult, error)
}

// Store reads, lists and writes objects.
type Store interface {
	ReadLister
	PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error
}
