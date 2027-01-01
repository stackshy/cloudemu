package mock

import (
	"context"
	"time"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

type Mock struct{}

// GetObject reads an object.
//
//cloudemu:operation lro
func (m *Mock) GetObject(ctx context.Context, bucket, key string) (*storagedriver.Object, error) {
	return nil, nil
}

// Probe answers the route table.
//
//cloudemu:nointercept route probe
func (m *Mock) Probe(ctx context.Context) bool { return true }

// Put has a variadic tail.
//
// cloudemu:operation lro is prose here, not a marker.
func (m *Mock) Put(ctx context.Context, opts ...storagedriver.Option) error { return nil }

//cloudemu:nointercept
func (m Mock) Lookup(context.Context, string) (d time.Duration, ok bool) { return 0, false }

func (m *Mock) SetClock(c Clock) {}

func (m *Mock) helper(ctx context.Context) {}

type Other struct{}

//cloudemu:operation lro
func (o *Other) Run(ctx context.Context) error { return nil }

//cloudemu:operation lro
func New() *Mock { return &Mock{} }
