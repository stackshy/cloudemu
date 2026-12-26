// Package accesscontextmanager provides an in-memory mock of the Google Access
// Context Manager control plane (accesscontextmanager.googleapis.com/v1). It
// models organization-scoped access policies and their nested access levels and
// service perimeters (VPC Service Controls), and the long-running operations
// their mutating RPCs return. It is control-plane only: IAM verbs, the
// replaceAll/commit batch verbs, gcpUserAccessBindings, and authorizedOrgsDescs
// are out of scope.
package accesscontextmanager

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"path"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	acmdriver "github.com/stackshy/cloudemu/v2/services/accesscontextmanager/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ acmdriver.AccessContextManager = (*Mock)(nil)

const (
	accessLevelsColl      = "accessLevels"
	servicePerimetersColl = "servicePerimeters"

	// policiesColl is also the scope the operations are listed in: an access
	// policy belongs to an organization, not to a project.
	policiesColl = "accessPolicies"

	kindPolicy           = "policy"
	kindAccessLevel      = "accessLevel"
	kindServicePerimeter = "servicePerimeter"

	// policyNumberSpan and policyNumberBase bound a minted policy number to a
	// stable 13-digit range, matching the shape of a real access-policy number.
	policyNumberSpan = 9_000_000_000_000
	policyNumberBase = 1_000_000_000_000

	// etagBytes is the number of hash bytes an opaque etag is derived from.
	etagBytes = 12

	// uint64Bytes is the width of a big-endian uint64 seed used in etag minting.
	uint64Bytes = 8
)

// Mock is the in-memory Access Context Manager control-plane implementation.
// Policies are keyed by their full resource name (accessPolicies/{number});
// children by accessPolicies/{number}/{coll}/{id}.
type Mock struct {
	mu sync.RWMutex

	policies   *memstore.Store[acmdriver.Policy]
	levels     *memstore.Store[acmdriver.Child]
	perimeters *memstore.Store[acmdriver.Child]

	etagSeq atomic.Uint64
	opts    *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store
}

// New creates a new Access Context Manager mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	return &Mock{
		policies:   memstore.New[acmdriver.Policy](),
		levels:     memstore.New[acmdriver.Child](),
		perimeters: memstore.New[acmdriver.Child](),
		opts:       opts,
		ops:        ops,
	}
}

// policyName builds the full resource name of a policy.
func policyName(number string) string { return policiesColl + "/" + number }

// childName builds the full resource name of a child (level or perimeter).
func childName(coll, policyNumber, id string) string {
	return policiesColl + "/" + policyNumber + "/" + coll + "/" + id
}

// policyNumber mints the stable numeric name component for a policy,
// deterministically from its parent+title so it is reproducible, then stored so
// a read never recomputes it.
func policyNumber(parent, title string) string {
	sum := sha256.Sum256([]byte(parent + "\x00" + title))
	n := binary.BigEndian.Uint64(sum[:8])%policyNumberSpan + policyNumberBase

	return strconv.FormatUint(n, 10)
}

// nextEtag returns a fresh opaque etag. It is minted at each mutation and stored
// on the resource, so reads are byte-stable and a patch changes it (matching the
// real API's optimistic-concurrency etag).
func (m *Mock) nextEtag(name string) string {
	seq := m.etagSeq.Add(1)

	buf := make([]byte, uint64Bytes)
	binary.BigEndian.PutUint64(buf, seq)
	sum := sha256.Sum256(append([]byte(name+"\x00"), buf...))

	return base64.StdEncoding.EncodeToString(sum[:etagBytes])
}

// newOp records the completed operation that did opType on target and returns
// it. policy or child is the resource as the call left it, both nil after a
// delete. The caller holds the write lock.
func (m *Mock) newOp(kind, opType, target string, policy *acmdriver.Policy, child *acmdriver.Child) (*acmdriver.Operation, error) {
	start := opdriver.Start{
		Name: "operations/" + idgen.GCPOperationID(m.opts.Clock.Now()), Kind: opdriver.KindLRO,
		Service: acmdriver.OperationService, Parent: policiesColl, Type: opType, Target: target,
	}

	var (
		rec opdriver.Operation
		err error
	)

	if kind == kindPolicy {
		rec, err = operations.RecordResult(m.ops, start, policy)
	} else {
		rec, err = operations.RecordResult(m.ops, start, child)
	}

	if err != nil {
		return nil, err
	}

	return &acmdriver.Operation{
		Name: rec.Name, Done: rec.Done, TargetName: target, Kind: kind, Type: opType, Policy: policy, Child: child,
	}, nil
}

// GetOperation returns an operation of this service, with the resource as the
// call left it.
func (m *Mock) GetOperation(ctx context.Context, name string) (*acmdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, acmdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	op := &acmdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Kind: kindOf(rec.Target), Type: rec.Type}
	if rec.Result == nil {
		return op, nil
	}

	if op.Kind == kindPolicy {
		op.Policy = &acmdriver.Policy{}
		err = json.Unmarshal(rec.Result, op.Policy)
	} else {
		op.Child = &acmdriver.Child{}
		err = json.Unmarshal(rec.Result, op.Child)
	}

	if err != nil {
		return nil, err
	}

	return op, nil
}

// kindOf is the kind of the resource with this name.
func kindOf(target string) string {
	switch path.Base(path.Dir(target)) {
	case accessLevelsColl:
		return kindAccessLevel
	case servicePerimetersColl:
		return kindServicePerimeter
	default:
		return kindPolicy
	}
}

// HasOperation reports whether name is an operation of this service.
//
//cloudemu:nointercept route probe
func (m *Mock) HasOperation(ctx context.Context, name string) bool {
	_, err := operations.Owned(ctx, m.ops, acmdriver.OperationService, name)

	return err == nil
}

// notFound builds the NOT_FOUND error carrying the full resource name.
func notFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "resource %q not found", name)
}
