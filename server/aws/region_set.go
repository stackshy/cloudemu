package aws

import (
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/awsregions"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/aws/s3"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
	cloudtraildriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Entry is one region of a RegionSet: its provider and what serves it.
type Entry struct {
	// Provider is nil in a server built from hand-made Drivers.
	Provider *awsprovider.Provider

	// router routes to the region's handlers. The default region has none: its
	// handlers are the ones the server was built with.
	router *server.Router
	scope  awsauthz.Scope
	events cloudtraildriver.EventRecorder
	// identities says who made the call an event is about.
	identities *awsidentity.Resolver
}

// newEntry returns the region d serves.
func newEntry(p *awsprovider.Provider, d *Drivers) *Entry {
	recorder, _ := d.CloudTrail.(cloudtraildriver.EventRecorder)

	return &Entry{
		Provider: p, scope: serverScope(d), events: recorder,
		identities: awsidentity.New(d.AccountID, d.authorizer(), d.STS),
	}
}

// regionHolder guards a single region's lazy construction. once ensures the
// (expensive) provider and handler build runs exactly once even under a burst
// of concurrent first requests to the same new region, without holding the
// set's lock across the build, so a first request to a new region never blocks
// requests to other regions.
type regionHolder struct {
	once  sync.Once
	entry *Entry
}

// RegionSet holds the regions of one AWS server. The server is one front for
// every region: it routes, authenticates and then resolves the region of the
// request, and only a request that got that far builds the region it names.
//
// Every region has its own provider and handlers. Global services (IAM, STS,
// Route 53, CloudFront, Global Accelerator, Savings Plans, OCM) need no special
// routing: the providers of all regions share the same global instances, so
// the handlers of any region read and write the one shared state.
type RegionSet struct {
	home   string // the default region
	server *server.Server
	// build returns a region AWS has and the set does not hold yet. Nil serves
	// every region from the default one: hand-made Drivers have no siblings.
	build func(region string) *Entry

	mu      sync.Mutex
	holders map[string]*regionHolder
	built   map[string]*Entry // regions whose build completed, for enumeration
}

// NewRegionSet returns the regions of base, whose own region is the default
// one. Another region gets a provider with the options and the global services
// of base on the first request that reaches it. wire returns the drivers of a
// region's provider; the inventory behind Cost Explorer and Resource Explorer
// spans all regions.
func NewRegionSet(base *awsprovider.Provider, wire func(*awsprovider.Provider) Drivers) *RegionSet {
	var s *RegionSet

	inventory := NewAggregatingInventory(func() []*resourcediscovery.Engine { return s.LiveEngines() })

	home := wire(base)
	home.CostExplorer, home.ResourceExplorerLister = inventory, inventory
	home.assemble()

	hs := handlers(home)

	s = newRegionSet(&home, newEntry(base, &home), hs)

	s.build = func(region string) *Entry {
		p := base.Sibling(region)
		d := wire(p)
		d.CostExplorer, d.ResourceExplorerLister = inventory, inventory
		d.Clock = home.Clock

		hs := handlers(d)
		e := newEntry(p, &d)

		rt, err := server.NewRouter(hs)
		if err != nil {
			panic(err) // the server was built from the same routes
		}

		e.router = rt

		return e
	}

	return s
}

// assemble gives hand-made Drivers without a clock the default one. The
// default clock of a server is set here and nowhere else.
func (d *Drivers) assemble() {
	if d.Clock == nil {
		d.Clock = config.NewOptions().Clock
	}
}

// newRegionSet returns a set that holds only home, the region d serves with
// the handlers hs.
func newRegionSet(d *Drivers, home *Entry, hs []server.Handler) *RegionSet {
	s := &RegionSet{home: home.scope.Region, holders: map[string]*regionHolder{}, built: map[string]*Entry{}}

	h := &regionHolder{entry: home}
	h.once.Do(func() {}) // the default region is never built
	s.holders[s.home] = h
	s.built[s.home] = home

	s.server = server.MustNew(newGates(d, s), append(hs, mounts(d)...)...)

	return s
}

// Server returns the server of the AWS port.
func (s *RegionSet) Server() *server.Server { return s.server }

// Known reports whether the set serves region: AWS has it, or it is the default
// region the provider was configured with.
func (s *RegionSet) Known(region string) bool { return region == s.home || awsregions.Known(region) }

// bucketEndpointRegion is the region whose endpoint creates S3 buckets anywhere.
const bucketEndpointRegion = "us-east-1"

type addressedKey struct{}

// address is a normalizer. It reads the region a request names, once, for the
// router and the scope stage: the one in its credential scope or registry
// Host, else the region of the API an unsigned execute-api request invokes,
// else the default region. A bucket goes to the region it is created in. It builds nothing and does not trust the name yet.
func (s *RegionSet) address(r *http.Request) *http.Request {
	region := requestRegion(r)
	if region == "" {
		region = s.home

		if apiID, _, ok := strings.Cut(r.Host, ".execute-api."); ok {
			region = s.apiRegion(apiID)
		}
	}

	// The us-east-1 endpoint creates a bucket in the region it is asked for.
	if region == bucketEndpointRegion {
		if bucket := s3.BucketRegion(r); bucket != "" && s.Known(bucket) {
			region = bucket
		}
	}

	return r.WithContext(context.WithValue(r.Context(), addressedKey{}, region))
}

// addressed returns the region address read from the request of ctx.
func addressed(ctx context.Context) string {
	region, _ := ctx.Value(addressedKey{}).(string)

	return region
}

// apiRegion returns the live region that owns the REST or HTTP API apiID, or
// the default region when none does. If several hold the id, the default region
// wins, then the first by name. It looks the id up instead of reading the
// Host, because "{apiId}.execute-api.localhost" names no region.
func (s *RegionSet) apiRegion(apiID string) string {
	providers := s.LiveProviders()
	owns := func(region string) bool {
		p := providers[region]

		return p != nil && (p.APIGatewayV2.HasAPI(apiID) || p.APIGateway.HasRestAPI(apiID))
	}

	if owns(s.home) {
		return s.home
	}

	for _, region := range slices.Sorted(maps.Keys(providers)) {
		if owns(region) {
			return region
		}
	}

	return s.home
}

// entryOf returns the region that serves r. Before the scope stage that is the
// region r names if it is live, else the default one: a request that has not
// authenticated builds nothing. After it, the region is built when needed.
func (s *RegionSet) entryOf(ctx context.Context) *Entry {
	if req, _ := scope.FromContext(ctx); req.Region != "" {
		return s.entry(req.Region)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.built[addressed(ctx)]; ok {
		return e
	}

	return s.built[s.home]
}

// router implements server.Gates.Router.
func (s *RegionSet) router(r *http.Request) *server.Router { return s.entryOf(r.Context()).router }

// holder returns the region's holder, creating an empty one under the lock.
// The lock is held only for this get-or-create, never across the build.
func (s *RegionSet) holder(region string) *regionHolder {
	s.mu.Lock()
	defer s.mu.Unlock()

	h, ok := s.holders[region]
	if !ok {
		h = &regionHolder{}
		s.holders[region] = h
	}

	return h
}

// entry returns the region's entry, building it once on first use.
func (s *RegionSet) entry(region string) *Entry {
	if s.build == nil {
		region = s.home
	}

	h := s.holder(region)
	h.once.Do(func() {
		e := s.build(region)

		s.mu.Lock()
		h.entry = e
		s.built[region] = e
		s.mu.Unlock()
	})

	return h.entry
}

// GetOrCreate returns the provider for region, building it if it does not exist
// yet. An empty region maps to the default region. Persist restore uses this to
// materialize a region that was captured in a snapshot but has no live provider
// yet.
func (s *RegionSet) GetOrCreate(region string) *awsprovider.Provider {
	if region == "" {
		region = s.home
	}

	return s.entry(region).Provider
}

// LiveProviders returns every built region's provider, keyed by region.
func (s *RegionSet) LiveProviders() map[string]*awsprovider.Provider {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make(map[string]*awsprovider.Provider, len(s.built))
	for region, e := range s.built {
		out[region] = e.Provider
	}

	return out
}

// LiveEngines returns the resource-discovery engine of every built region, for
// the cross-region cost/Resource-Explorer aggregator.
func (s *RegionSet) LiveEngines() []*resourcediscovery.Engine {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]*resourcediscovery.Engine, 0, len(s.built))

	for _, e := range s.built {
		if e.Provider != nil && e.Provider.ResourceDiscovery != nil {
			out = append(out, e.Provider.ResourceDiscovery)
		}
	}

	return out
}

// Close stops the background work of every built region's provider, so the
// set itself is the closer the assembly layer tracks across a reset swap. The
// global services every region shares are closed once. Close is safe to call
// more than once; it never closes engines.
func (s *RegionSet) Close() error {
	providers := s.LiveProviders()
	closers := make([][]io.Closer, 0, len(providers))

	for _, p := range providers {
		closers = append(closers, lifecycle.Discover(p).Closers)
	}

	return lifecycle.CloseAll(closers...)
}

// AggregatingInventory fans ListAll/List out over every live region's engine, so
// Cost Explorer sums all regions and Resource Explorer's aggregator index spans
// them. It satisfies both services/cost.Inventory and
// resourceexplorer2.ResourceLister structurally.
type AggregatingInventory struct {
	engines func() []*resourcediscovery.Engine
}

// NewAggregatingInventory returns a cross-region inventory that queries every
// engine the supplied function reports at call time (so newly-created regions
// are included automatically). Assign it to Drivers.CostExplorer and
// Drivers.ResourceExplorerLister.
func NewAggregatingInventory(engines func() []*resourcediscovery.Engine) *AggregatingInventory {
	return &AggregatingInventory{engines: engines}
}

// ListAll concatenates every region's inventory (each engine lists only its own
// region's resources, so the union has no duplicates).
func (a *AggregatingInventory) ListAll(ctx context.Context) ([]resourcediscovery.Resource, error) {
	var all []resourcediscovery.Resource

	for _, e := range a.engines() {
		rs, err := e.ListAll(ctx)
		if err != nil {
			return nil, err
		}

		all = append(all, rs...)
	}

	return all, nil
}

// List concatenates every region's filtered inventory for the query.
//
//nolint:gocritic // q is by value to satisfy resourcediscovery.Engine.List and the ResourceLister interface.
func (a *AggregatingInventory) List(ctx context.Context, q resourcediscovery.Query) ([]resourcediscovery.Resource, error) {
	var all []resourcediscovery.Resource

	for _, e := range a.engines() {
		rs, err := e.List(ctx, q)
		if err != nil {
			return nil, err
		}

		all = append(all, rs...)
	}

	return all, nil
}
