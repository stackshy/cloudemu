// Package vpclattice provides an in-memory mock of the AWS VPC Lattice control
// plane. It satisfies services/vpclattice/driver so the real
// aws-sdk-go-v2/service/vpclattice client works against it via the AWS server
// (REST-JSON, path + method routing).
package vpclattice

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/vpclattice/driver"
)

// Compile-time check that Mock implements the driver contract.
var _ driver.VPCLattice = (*Mock)(nil)

const (
	authTypeNone = "NONE"

	statusCreateInProgress = "CREATE_IN_PROGRESS"
)

// VPCDescriber looks VPCs up so an association can be refused for a VPC that
// does not exist. The networking driver satisfies it.
type VPCDescriber interface {
	DescribeVPCs(ctx context.Context, ids []string) ([]netdriver.VPCInfo, error)
}

// targetList is the stored targets of one target group and tagMap the stored
// tags of one resource: named so their stores hand each writer a clone.
type (
	targetList []driver.RegisteredTarget
	tagMap     map[string]string
)

// Mock is an in-memory mock of AWS VPC Lattice.
type Mock struct {
	serviceNetworks *memstore.Store[*driver.ServiceNetwork]   // keyed by service-network ID
	services        *memstore.Store[*driver.Service]          // keyed by service ID
	listeners       *memstore.Store[*driver.Listener]         // keyed by listener ID
	rules           *memstore.Store[*driver.Rule]             // keyed by rule ID
	targetGroups    *memstore.Store[*driver.TargetGroup]      // keyed by target-group ID
	targets         *memstore.Store[targetList]               // keyed by target-group ID
	snVpcAssocs     *memstore.Store[*driver.SNVpcAssociation] // keyed by association ID
	snSvcAssocs     *memstore.Store[*driver.SNServiceAssociation]
	snResAssocs     *memstore.Store[*driver.SNResourceAssociation]
	resourceConfigs *memstore.Store[*driver.ResourceConfiguration]
	resourceGws     *memstore.Store[*driver.ResourceGateway]
	accessLogSubs   *memstore.Store[*driver.AccessLogSubscription]
	authPolicies    *memstore.Store[*driver.AuthPolicy]         // keyed by resource identifier
	resourcePolics  *memstore.Store[string]                     // keyed by resource ARN
	domainVerifs    *memstore.Store[*driver.DomainVerification] // keyed by verification ID
	tags            *memstore.Store[tagMap]                     // keyed by resource ARN
	opts            *config.Options
	networking      VPCDescriber // optional; nil skips VPC existence checks
	statusSettle    *settle.Set  // resource id (targets: groupID|target) -> CREATE_IN_PROGRESS/INITIAL window
	mu              sync.Mutex   // serializes read-modify-write on stored records

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns a VPC Lattice mock.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:          writes,
		serviceNetworks: memstore.New[*driver.ServiceNetwork](counted),
		services:        memstore.New[*driver.Service](counted),
		listeners:       memstore.New[*driver.Listener](counted),
		rules:           memstore.New[*driver.Rule](counted),
		targetGroups:    memstore.New[*driver.TargetGroup](counted),
		targets:         memstore.New[targetList](counted),
		snVpcAssocs:     memstore.New[*driver.SNVpcAssociation](counted),
		snSvcAssocs:     memstore.New[*driver.SNServiceAssociation](counted),
		snResAssocs:     memstore.New[*driver.SNResourceAssociation](counted),
		resourceConfigs: memstore.New[*driver.ResourceConfiguration](counted),
		resourceGws:     memstore.New[*driver.ResourceGateway](counted),
		accessLogSubs:   memstore.New[*driver.AccessLogSubscription](counted),
		authPolicies:    memstore.New[*driver.AuthPolicy](counted),
		resourcePolics:  memstore.New[string](counted),
		domainVerifs:    memstore.New[*driver.DomainVerification](counted),
		tags:            memstore.New[tagMap](counted),
		opts:            opts,
		statusSettle:    settle.NewSet(),
	}
}

// SetNetworking wires the VPC lookup used to validate VPC associations. Without
// it (a standalone mock) VPC ids are accepted as given.
func (m *Mock) SetNetworking(n VPCDescriber) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.networking = n
}

// beginSettle starts the CREATE_IN_PROGRESS window for a resource id. It is a
// no-op unless async settling is enabled.
func (m *Mock) beginSettle(id string) {
	m.statusSettle.Begin(id, statusCreateInProgress, m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultLatticeSettle))
}

// observe overlays the settle window onto a stored final status.
func (m *Mock) observe(id, final string) string {
	return m.statusSettle.State(id, m.opts.Clock.Now(), final)
}

// now returns the current time (via the injectable clock) in RFC 3339, the
// wire format the VPC Lattice REST-JSON deserializers parse for timestamps.
func (m *Mock) now() string {
	return m.opts.Clock.Now().UTC().Format(time.RFC3339)
}

// arn builds a vpc-lattice ARN for the given resource path.
func (m *Mock) arn(resource string) string {
	return idgen.AWSARN("vpc-lattice", m.opts.Region, m.opts.AccountID, resource)
}

// writeTags stores create-time tags against a resource ARN so the standard
// create-with-tags → ListTagsForResource flow round-trips. Caller holds m.mu.
func (m *Mock) writeTags(arn string, tags map[string]string) {
	if len(tags) == 0 {
		return
	}

	cur := make(map[string]string, len(tags))
	for k, v := range tags {
		cur[k] = v
	}

	m.tags.Set(arn, cur)
}

// idFromIdentifier accepts either a bare ID or a full ARN and returns the ID
// (the segment after the last "/"). VPC Lattice APIs accept both forms.
func idFromIdentifier(identifier string) string {
	if i := strings.LastIndex(identifier, "/"); i >= 0 {
		return identifier[i+1:]
	}

	return identifier
}

// sortedValues returns a store's values sorted by key, each deep-copied via
// clone, the shared List implementation for every resource group.
func sortedValues[T any](all map[string]*T, clone func(*T) T) []T {
	ids := make([]string, 0, len(all))
	for id := range all {
		ids = append(ids, id)
	}

	sort.Strings(ids)

	out := make([]T, 0, len(all))
	for _, id := range ids {
		out = append(out, clone(all[id]))
	}

	return out
}
