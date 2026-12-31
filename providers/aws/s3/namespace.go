package s3

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// NameReservation is the process-wide S3 bucket-name namespace, shared across
// every regional S3 mock so bucket names are globally unique, as in
// real S3, where a bucket name taken in any region cannot be re-created in
// another. Each region owns its own bucket data plane (a separate *Mock), but
// they all consult one NameReservation, so CreateBucket rejects a name already
// held in ANY region with BucketAlreadyExists. It also knows which region holds
// a bucket, so every region can list the buckets of the account.
//
// A nil *NameReservation is inert: an S3 mock with no reservation wired enforces
// only its own per-mock uniqueness (the single-region library default), keeping
// the library path byte-for-byte identical to before multi-region isolation.
type NameReservation struct {
	mu    sync.Mutex
	names map[string]driver.BucketInfo
}

// NewNameReservation returns an empty shared bucket-name namespace.
func NewNameReservation() *NameReservation {
	return &NameReservation{names: map[string]driver.BucketInfo{}}
}

// reserve claims the name of a bucket, returning false when it is already held
// (in this or any other region). A nil receiver always succeeds, so an unwired
// mock enforces only its own store's uniqueness.
func (r *NameReservation) reserve(b driver.BucketInfo) bool {
	if r == nil {
		return true
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, taken := r.names[b.Name]; taken {
		return false
	}

	r.names[b.Name] = b

	return true
}

// release frees name so it can be re-created (after DeleteBucket). A nil
// receiver and an unknown name are both no-ops.
func (r *NameReservation) release(name string) {
	if r == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.names, name)
}

// has reports whether name is held in any region. A nil receiver holds nothing.
func (r *NameReservation) has(name string) bool {
	_, ok := r.find(name)

	return ok
}

// find returns the bucket that holds name, with the region that serves it.
func (r *NameReservation) find(name string) (driver.BucketInfo, bool) {
	if r == nil {
		return driver.BucketInfo{}, false
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	b, ok := r.names[name]

	return b, ok
}

// list returns the buckets of every region by name.
func (r *NameReservation) list() []driver.BucketInfo {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.SortedFunc(maps.Values(r.names), func(a, b driver.BucketInfo) int { return strings.Compare(a.Name, b.Name) })
}
