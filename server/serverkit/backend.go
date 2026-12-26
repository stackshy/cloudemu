package serverkit

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/topology"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/seed"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// backendK8s names the Kubernetes data plane: its Backend and its snapshot key.
// It is not one of the --providers.
const backendK8s = "kubernetes"

// Backend is what serve runs behind one listener: the wire handler and the
// capabilities the shared features (net, cost, ticks, seed, shutdown) use. A
// nil capability means the backend has none, and the feature skips it. The
// drivers in it are raw mocks: serve's own reads are not caller requests, so
// they are never recorded, failed or slowed.
type Backend struct {
	Name      string
	Handler   http.Handler
	Topology  *topology.Engine                   // nil when the backend has no network model
	Inventory func() []*resourcediscovery.Engine // every live engine (AWS has one per region)
	Ticks     []TickSource                       // time-driven work, each source on its own interval
	Closer    io.Closer                          // stops the background work when the set is swapped out
	Seed      *seed.Target
}

// TickSource is time-driven work that runs every Interval. Zero turns it off.
type TickSource struct {
	Interval time.Duration
	List     func() []config.Tickable
}

// builtProvider is one freshly built cloud: its Backend and what the state
// features read from it.
type builtProvider struct {
	backend Backend
	snap    persist.Services     // nil for aws, whose targets are discovered per region
	mux     *awsserver.RegionMux // non-nil only for aws
}

// backend returns the running Backend called name, or nil.
func (s *providerSet) backend(name string) *Backend {
	for _, b := range s.running {
		if b.Name == name {
			return b
		}
	}

	return nil
}

// seedTargets returns the seed target of every backend that has one.
func (s *providerSet) seedTargets() map[string]seed.Target {
	out := make(map[string]seed.Target, len(s.running))

	for _, b := range s.running {
		if b.Seed != nil {
			out[b.Name] = *b.Seed
		}
	}

	return out
}

// currentBackends returns the backends of the current set. The slice does not
// change after the set is swapped in.
func (a *App) currentBackends() []*Backend {
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	return a.running
}

// tickables returns what tick source i of the backend called name ticks now.
func (a *App) tickables(name string, i int) []config.Tickable {
	a.rebuildMu.Lock()
	b := a.backend(name)
	a.rebuildMu.Unlock()

	return b.Ticks[i].List()
}

// serviceTicks is the tick source of a cloud's services.
func (a *App) serviceTicks(list func() []config.Tickable) []TickSource {
	return []TickSource{{Interval: a.cfg.TickInterval, List: list}}
}

// k8sBackendFor is the Backend of the Kubernetes data plane k8s behind h. It
// ticks on its own interval, so --tick-interval 0 leaves it running: the
// staged Pod lifecycle and CronJobs stay gated on --k8s-progression, but
// NoExecute taint eviction is always on.
func (a *App) k8sBackendFor(k8s *kubernetes.APIServer, h http.Handler) *Backend {
	interval := a.cfg.K8sProgressionInterval
	if interval <= 0 {
		interval = defaultK8sProgressionInterval
	}

	tick := tickFunc(func(ctx context.Context, _ time.Time) bool { return k8s.TickAll(ctx) })

	return &Backend{
		Name:    backendK8s,
		Handler: h,
		Ticks:   []TickSource{{Interval: interval, List: func() []config.Tickable { return []config.Tickable{tick} }}},
	}
}

// oneInventory is the Inventory of a cloud with a single discovery engine.
func oneInventory(e *resourcediscovery.Engine) func() []*resourcediscovery.Engine {
	return func() []*resourcediscovery.Engine { return []*resourcediscovery.Engine{e} }
}

// regionTickables returns the Tickables of every live AWS region, each once:
// the regions share the global services.
func regionTickables(mux *awsserver.RegionMux) []config.Tickable {
	live := mux.LiveProviders()
	lists := make([][]config.Tickable, 0, len(live))

	for _, prov := range live {
		lists = append(lists, prov.Tickables())
	}

	return lifecycle.Ticks(lists...)
}
