// Package serverkit is the shared assembly layer for the standalone emulator.
//
// It builds every selected provider, fronts each with the /_cloudemu admin
// control plane, wires the shared Kubernetes data-plane, persistence, seeding,
// and TLS, binds the listeners, and owns the serve/shutdown/snapshot lifecycle.
// It is the source of truth for cmd/cloudemu/serve.go, and the seam the
// batteries-included contrib/server adopts in a follow-up so the two
// entrypoints don't drift.
//
// The App owns the real data-plane engines (embedded Postgres, miniredis,
// Docker containers) passed in Config.Engines. Each provider set reaches them
// through its own view. A reset swap closes the outgoing providers, so the
// background work of the replaced state (deliveries, drains, Live Tail
// sessions) stops, closes the outgoing view, waits for its calls and empties
// the engines with ResetEngine; the App closes the engines once, after the
// final save. cmd/cloudemu passes no engines.
package serverkit

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/timetravel"
	"github.com/stackshy/cloudemu/v2/features/topology"
	"github.com/stackshy/cloudemu/v2/features/vcr"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	eksprov "github.com/stackshy/cloudemu/v2/providers/aws/eks"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/seed"
	"github.com/stackshy/cloudemu/v2/server/admin"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cgrpc "github.com/stackshy/cloudemu/v2/server/grpc"
	bigtableadmingrpc "github.com/stackshy/cloudemu/v2/server/grpc/bigtableadmin"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
	btdriver "github.com/stackshy/cloudemu/v2/services/bigtable/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// errEnginesInBaseOptions is returned when Config.BaseOptions carries an
// engine: engines go in Config.Engines, so the App owns and closes them.
var errEnginesInBaseOptions = errors.New("engines go in Config.Engines, not Config.BaseOptions")

// errUnknownStrategy is returned when Config.PersistStrategy is not one of the
// four supported values.
var errUnknownStrategy = errors.New("unknown persist strategy (want scheduled, on-request, on-shutdown, or manual)")

// defaultShutdownTimeout is the grace period applied when Config leaves
// ShutdownTimeout unset.
const defaultShutdownTimeout = 10 * time.Second

// defaultK8sProgressionInterval is the real-time cadence at which the
// Kubernetes ticker (staged Pod lifecycle, taint-eviction expiry) runs when Config leaves the interval unset.
const defaultK8sProgressionInterval = time.Second

// serverReadHeaderTimeout bounds how long a client may take to send request
// headers, closing the Slowloris hole a zero timeout leaves open.
const serverReadHeaderTimeout = 10 * time.Second

// Provider names, shared by the build and bind switches.
const (
	providerAWS   = "aws"
	providerAzure = "azure"
	providerGCP   = "gcp"
	providerOCI   = "oci"
)

// closer is the Close() surface of a *Provider, called on the outgoing set
// after a rebuild swap and on shutdown to stop its services' background work
// (deliveries, drains, Live Tail sessions). It never closes engines.
type closer interface{ Close() error }

// Config is the flat data seam serverkit assembles a server from. Both
// entrypoints fill it: cmd/cloudemu from its serve flags, contrib/server from
// its engine flags. It carries no behavior.
type Config struct {
	Providers []string // selected providers, already parsed: aws,azure,gcp,oci

	Host          string            // host/interface to bind
	Ports         map[string]string // per-provider bind ports, keys aws/azure/gcp/oci (and optionally k8s)
	K8sPort       string            // shared Kubernetes data-plane port; empty disables it
	GCPGRPCPort   string            // GCP gRPC transport port (health+reflection); empty disables it
	AdvertiseHost string            // host the Kubernetes endpoint is advertised at (default: derived from Host)

	// K8sProgression enables KWOK-style staged Pod lifecycle on the data plane:
	// client-created Pods start Pending and visibly advance to Running on a
	// real-time ticker. Default off keeps Pods instant-Running. Controller Pods
	// (Deployments etc.) always come up Running.
	K8sProgression         bool
	K8sProgressionInterval time.Duration // ticker cadence for staged progression (default 1s)

	// TickInterval is how often serve calls the services' Tick, for example
	// to evaluate CloudWatch alarms that are due. Zero or less turns it off.
	TickInterval time.Duration

	// K8sNodes is the number of synthetic Nodes each cluster seeds, fixed at
	// creation. Default (0 or 1) is a single node. >1 opts clusters into the
	// multi-node first-fit scheduler (nodeSelector/taints/resource requests).
	K8sNodes int

	AzureSubscription string // Azure subscription GUID reported by the emulator (last-wins WithAccountID)

	OCIKMSEndpointDomain string // domain for per-vault OCI KMS endpoint hosts; empty keeps the plain address

	Admin bool // mount the /_cloudemu control plane

	// AdminToken is the bearer token the /_cloudemu endpoints (all but health)
	// demand when EnforceAuth is on. Empty means serve generates a random one.
	// AdminTokenFile, when set, receives the token (mode 0600) so local tooling
	// can pick it up. Both are ignored when EnforceAuth is off.
	AdminToken     string
	AdminTokenFile string

	Persist             bool          // save/restore state around the process lifetime
	StateFile           string        // path to the JSON state snapshot
	PersistMetadataOnly bool          // omit object bodies from the snapshot
	PersistStrategy     string        // when/how to save: scheduled|on-request|on-shutdown|manual (default scheduled)
	PersistInterval     time.Duration // ticker cadence for the scheduled strategy (default 15s)
	InitDir             string        // apply every *.json fixture in this dir on boot

	TLSCert  string   // PEM cert for the Azure HTTPS endpoint (empty: self-signed)
	TLSKey   string   // PEM key matching TLSCert
	TLSHosts []string // extra SAN hosts for the generated self-signed cert
	// AzureCertFile, when set, receives the certificate the Azure listener
	// serves (PEM), so local tools can trust it. It is written ahead of
	// EndpointsFile.
	AzureCertFile string

	Latency     time.Duration // artificial latency added to every emulated call
	LogRequests bool          // log every HTTP request
	Quiet       bool          // suppress the startup banner
	EnforceAuth bool          // require authentication on each request
	AsyncSettle bool          // report transient lifecycle states for a short settle window

	// VCR record/replay of the wire protocol. VCRMode is "" (off), "record", or
	// "replay"; VCRCassette is the JSON cassette file (loaded in replay, written
	// in record); VCRStrict makes a replay miss fail (501) rather than fall
	// through to the real handler.
	VCRMode     string
	VCRCassette string
	VCRStrict   bool

	EndpointsFile   string        // write resolved endpoints as JSON here
	ShutdownTimeout time.Duration // grace period for in-flight requests on shutdown

	BaseOptions []config.Option // identity options every provider is built with; never engines
	Out         io.Writer       // banner/diagnostics sink (default: os.Stdout)

	// Engines are the real data-plane engines (contrib/server). The App owns
	// them from New on and closes them after the final save.
	Engines Engines
}

// App is a fully-wired, not-yet-serving emulator. New builds and populates the
// backends; Serve binds the listeners and runs until the context is canceled.
type App struct {
	cfg Config
	out io.Writer

	sel           []string
	baseOpts      []config.Option
	advertiseHost string
	k8sPort       string

	backends   map[string]*admin.Backend
	k8sBackend *admin.Backend

	// adminToken gates the control plane under EnforceAuth ("" leaves it open).
	adminToken string

	// engines are the raw engines from Config.Engines. Each provider set uses
	// them through its own view, providerSet.engineSet.
	engines Engines

	// gate holds the write scope of every request, gRPC call, seed and tick.
	// It runs on the options clock and is in baseOpts, so background work in
	// the providers enters the same Gate.
	gate *snapshot.Gate

	// ticker runs the background ticks: the opt-in Kubernetes progression and
	// the services' Tick. Built in New, started in Serve, stopped in shutdown.
	ticker *scheduler

	// flusher owns every automatic persistence save (nil unless --persist). Its
	// dirty flag is flipped by the request-boundary seam and the mutating admin
	// ops.
	flusher *flusher

	// timetravel holds named in-memory state snapshots for rewind/fork, layered
	// on the same whole-emulator capture/restore the snapshot endpoint uses. It
	// survives resets (the registry is not part of provider state), so a rewind
	// can undo a reset.
	timetravel *timetravel.Registry

	// vcr records or replays the wire protocol when --vcr is set (nil when off).
	// It wraps each provider handler outermost: inside the admin control plane
	// (so /_cloudemu is never recorded) but outside the dirty/persist seam, so
	// replay short-circuits before dirtying state and record captures the final
	// response the real handlers produced.
	vcr *vcr.VCR

	// chaos and injector fail or slow provider calls on request of the
	// /_cloudemu/chaos and /_cloudemu/inject endpoints. They are interceptors
	// in baseOpts, so every provider set runs them. A reset clears them; a
	// restore or rewind replaces provider state only and leaves them.
	chaos    *chaos.Engine
	injector *inject.Injector

	// rebuildMu serializes resets so two concurrent /_cloudemu/reset calls can't
	// interleave and leave providers wired to different Kubernetes instances. It
	// also guards which provider set is current.
	rebuildMu sync.Mutex
	*providerSet

	// exportMu guards an in-flight state export (flusher save or admin snapshot)
	// against provider teardown: every export holds it for read across the whole
	// ExportAll, and closeProviders takes it for write before Close()ing the
	// outgoing providers, so a rebuild/reset never stops their background work
	// mid-export. It is a distinct lock from
	// rebuildMu (held only for the export duration, never while swapping), so the
	// two never form a cycle.
	exportMu sync.RWMutex
}

// providerSet is one generation of the emulated clouds: the providers of one
// rebuild and everything read through them. swapFresh fills it, then makes it
// the App's current set in one assignment; no field changes after that, so a
// reader that takes several fields under rebuildMu gets them from one set.
type providerSet struct {
	// k8s is the shared Kubernetes data plane, nil when it is off. The
	// progression ticker reads it each tick.
	k8s         *kubernetes.APIServer
	targets     map[string]seed.Target
	snapTargets map[string]persist.Services // NON-AWS providers; AWS is expanded per region from awsMux
	netEngine   *topology.Engine
	discovery   map[string]*resourcediscovery.Engine // NON-AWS providers; AWS cost fans out over awsMux regions
	// awsMux is the AWS region-dispatch mux. AWS state is per region, so
	// snapshot/restore/seed/cost/reset enumerate live regions through it rather
	// than through the single-value maps above. Nil when AWS is not selected.
	awsMux    *awsserver.RegionMux
	tickables []config.Tickable // NON-AWS providers; AWS regions are enumerated from awsMux
	providers []closer          // Close()d when the set is swapped out
	// engineSet is the set's view of the engines, closed with the set.
	engineSet *engineSet
	// gcpBigtable is the GCP bigtable Admin store. The gRPC BigtableAdmin servers
	// resolve it per-RPC through currentBigtableAdmin so they always target the
	// live store, exactly as the REST handler reads the current handler from its
	// admin.Backend. Nil when GCP is not selected.
	gcpBigtable btdriver.Admin
}

// New builds every selected provider behind its admin backend, restores any
// persisted state, and applies init-dir fixtures: everything up to binding the
// listeners. The returned App is ready to Serve.
func New(cfg *Config) (*App, error) {
	if err := normalizePersist(cfg); err != nil {
		return nil, err
	}

	out := cfg.Out
	if out == nil {
		out = os.Stdout
	}

	k8sPort := cfg.K8sPort
	if k8sPort == "" {
		k8sPort = cfg.Ports["k8s"]
	}

	baseOpts := baseOptsFor(cfg)
	o := config.NewOptions(baseOpts...)

	if e := enginesFromOptions(o); e.anySet() {
		return nil, errEnginesInBaseOptions
	}

	gate := snapshot.NewGate(o.Clock)
	engine, injector := chaos.New(o.Clock), inject.NewInjector()

	a := &App{
		cfg:           *cfg,
		out:           out,
		sel:           cfg.Providers,
		baseOpts:      append(baseOpts, config.WithStateGate(gate), config.WithInterceptors(engine, injector)),
		gate:          gate,
		chaos:         engine,
		injector:      injector,
		engines:       cfg.Engines,
		advertiseHost: advertiseHostFor(cfg.AdvertiseHost, cfg.Host),
		k8sPort:       k8sPort,
		backends:      make(map[string]*admin.Backend, len(cfg.Providers)),
		providerSet:   &providerSet{},
	}
	for _, p := range cfg.Providers {
		a.backends[p] = admin.NewBackend(nil)
	}

	if k8sPort != "" {
		a.k8sBackend = admin.NewBackend(nil)
	}

	if cfg.Persist {
		a.flusher = a.newFlusher()
	}

	if err := a.setupAdminToken(); err != nil {
		return nil, err
	}

	// Build the VCR engine BEFORE Rebuild, since swapFresh wraps each fresh
	// handler with it.
	if err := a.configureVCR(); err != nil {
		return nil, err
	}

	// Populate the backends before serving. A provider struct that
	// snapshot.Discover refuses fails here, not at the first save.
	if err := a.Rebuild(); err != nil {
		return nil, err
	}

	a.ticker = a.newTicker()

	// The registry captures/restores whole-emulator state through the same funcs
	// the snapshot endpoint uses, so rewind/fork reuse persist.ExportAll/RestoreAll.
	a.timetravel = timetravel.New(config.RealClock{}, a.snapshot, a.restore)

	if err := a.applyBootState(); err != nil {
		return nil, err
	}

	// reset wipes all state, so warn if it's reachable off the loopback, e.g. a
	// shared instance bound with --host 0.0.0.0, where anyone on the network
	// could POST /_cloudemu/reset.
	if w := dangerWarning(cfg); w != "" {
		fmt.Fprintln(os.Stderr, w)
	}

	return a, nil
}

// normalizePersist fills in the persistence-strategy defaults and validates the
// strategy. It is a no-op when --persist is off. Defaulting here means both
// entrypoints (and library callers) get the same scheduled/15s behavior without
// each repeating it.
func normalizePersist(cfg *Config) error {
	if !cfg.Persist {
		return nil
	}

	if cfg.PersistStrategy == "" {
		cfg.PersistStrategy = DefaultPersistStrategy
	}

	switch cfg.PersistStrategy {
	case StrategyScheduled, StrategyOnRequest, StrategyOnShutdown, StrategyManual:
	default:
		return fmt.Errorf("%w: %q", errUnknownStrategy, cfg.PersistStrategy)
	}

	if cfg.PersistInterval <= 0 {
		cfg.PersistInterval = DefaultPersistInterval
	}

	return nil
}

// newFlusher builds the App's flusher, injecting a save closure that reads the
// live snapshot targets under rebuildMu (the same guard swapFresh/shutdown use)
// so a concurrent reset can't race the export.
func (a *App) newFlusher() *flusher {
	save := func(ctx context.Context, includeAssets bool) error {
		// Hold the export read-guard across the whole save so a concurrent
		// Rebuild()/reset cannot Close() the providers being exported (see
		// exportMu). rebuildMu is taken only to read the current snapshot targets.
		a.exportMu.RLock()
		defer a.exportMu.RUnlock()

		// Capture the provider targets AND the Kubernetes data plane in ONE
		// rebuildMu section: reading them under separate locks could pair a stale
		// a.k8s from before a reset with fresh targets after it (a dangling-UID
		// hazard). exportSnapshot then captures providers before k8s.
		a.rebuildMu.Lock()
		targets, err := a.snapTargetsLocked()
		k8s := a.k8s
		a.rebuildMu.Unlock()

		if err != nil {
			return err
		}

		return snapshotState(ctx, a.cfg.StateFile, includeAssets, targets, k8s)
	}

	return newFlusher(
		a.cfg.PersistStrategy,
		a.cfg.PersistInterval,
		!a.cfg.PersistMetadataOnly, // every save honors the asset setting (bodies on by default)
		save,
		a.out,
		a.cfg.Quiet,
		a.cfg.StateFile,
	)
}

// markDirty records a state mutation for the flusher. It is a no-op when
// persistence is off (flusher nil), so callers need no guard.
func (a *App) markDirty() {
	a.flusher.markDirty()
}

// configureVCR builds the record/replay engine from the config when --vcr is
// set (a no-op otherwise). Replay loads the cassette eagerly here, so a bad path
// fails New rather than the first request.
func (a *App) configureVCR() error {
	if a.cfg.VCRMode == "" {
		return nil
	}

	v, err := vcr.New(vcr.Options{
		Mode:         vcr.Mode(a.cfg.VCRMode),
		CassettePath: a.cfg.VCRCassette,
		Strict:       a.cfg.VCRStrict,
	})
	if err != nil {
		return err
	}

	a.vcr = v

	return nil
}

// wrapVCR decorates a provider handler with the record/replay middleware,
// tagged with its provider name so a single shared cassette disambiguates
// identical paths across providers. It is a no-op (returns h unchanged) when VCR
// is off, so there is zero overhead on the hot path.
func (a *App) wrapVCR(h http.Handler, provider string) http.Handler {
	if a.vcr == nil {
		return h
	}

	return a.vcr.Wrap(h, provider)
}

// persistBanner is the persistence summary shown in the startup banner.
func (a *App) persistBanner() persistInfo {
	return persistInfo{
		on:        a.cfg.Persist,
		strategy:  a.cfg.PersistStrategy,
		interval:  a.cfg.PersistInterval,
		stateFile: a.cfg.StateFile,
	}
}

// baseOptsFor clones Config.BaseOptions and appends the latency/auth/settle options, so
// the caller's slice is never mutated and buildProvider's Azure copy starts from
// a stable base.
func baseOptsFor(cfg *Config) []config.Option {
	baseOpts := append([]config.Option(nil), cfg.BaseOptions...)

	if cfg.Latency > 0 {
		baseOpts = append(baseOpts, config.WithLatency(cfg.Latency))
	}

	if cfg.EnforceAuth {
		baseOpts = append(baseOpts, config.WithEnforceAuth())
	}

	if cfg.AsyncSettle {
		baseOpts = append(baseOpts, config.WithAsyncSettle())
	}

	return baseOpts
}

// applyBootState restores persisted state and applies init-dir fixtures onto the
// freshly-built providers before serving, so the first request already sees the
// boot state. Restore runs first; init fixtures apply on top.
func (a *App) applyBootState() error {
	if a.cfg.Persist {
		// New() runs this single-threaded before Serve binds listeners, so reading
		// the live targets / k8s (both set by the Rebuild() in New) is safe here;
		// the helpers still take rebuildMu, which is uncontended at this point.
		targets, err := a.snapTargetsLocked()
		if err != nil {
			return err
		}

		if err := restoreState(context.Background(), a.cfg.StateFile, targets, a.awsRegionEnsure(), a.k8s); err != nil {
			return fmt.Errorf("restore persisted state: %w", err)
		}
	}

	if a.cfg.InitDir != "" {
		if err := applyInitDir(context.Background(), a.cfg.InitDir, a.targets); err != nil {
			return fmt.Errorf("apply init dir: %w", err)
		}
	}

	return nil
}

// Rebuild reconstructs a fresh Kubernetes server and every selected provider
// from scratch and swaps them in atomically: this is what /_cloudemu/reset
// calls to hand a test suite a clean slate without restarting the process.
// After the swap it stops the replaced providers' background work, closes
// their engine view, waits for their engine calls and empties the engines
// with ResetEngine. The engines keep running. When a provider fails to build
// it keeps the running set, stops the fresh providers, closes the fresh
// engine view without emptying the engines, and returns the error. A rebuild
// also ends every injected fault and chaos scenario.
func (a *App) Rebuild() error {
	if err := a.replaceProviders(); err != nil {
		return err
	}

	a.injector.Reset()
	a.chaos.Stop()
	a.chaos.Reset()

	return nil
}

// replaceProviders is Rebuild without ending the faults, for a restore.
func (a *App) replaceProviders() error {
	old, err := a.swapFresh()
	a.closeProviders(old.providers)
	// On an error old is the discarded fresh set; the running set still uses the
	// engines' data.
	a.retireEngineSet(old.engineSet, err == nil)

	return err
}

// retireEngineSet closes the engine view of a provider set that no longer
// serves, waits for its in-flight engine calls up to the shutdown timeout,
// then, when reset is set, resets the engines so the fresh set starts empty.
// Like closeProviders it holds exportMu, so no export reads an engine while it
// is emptied. Boot has no replaced set.
func (a *App) retireEngineSet(old *engineSet, reset bool) {
	if old == nil {
		return
	}

	a.exportMu.Lock()
	defer a.exportMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), a.shutdownTimeout())
	defer cancel()

	if err := old.close(ctx); err != nil {
		fmt.Fprintf(a.out, "warning: reset: %v\n", err)
	}

	if !reset {
		return
	}

	if err := a.engines.resetEngines(ctx); err != nil {
		fmt.Fprintf(a.out, "warning: reset engines: %v\n", err)
	}
}

// shutdownTimeout is Config.ShutdownTimeout, or its default when unset.
func (a *App) shutdownTimeout() time.Duration {
	if a.cfg.ShutdownTimeout > 0 {
		return a.cfg.ShutdownTimeout
	}

	return defaultShutdownTimeout
}

// closeEngines closes set, the engine view of the last provider set, waits for
// its calls until ctx ends, and closes every engine. Only shutdown calls it,
// after the final save, and Serve shuts down once.
func (a *App) closeEngines(ctx context.Context, set *engineSet) {
	if err := set.close(ctx); err != nil {
		fmt.Fprintf(a.out, "warning: closing engines: %v\n", err)
	}

	if err := a.engines.closeEngines(); err != nil {
		fmt.Fprintf(a.out, "warning: closing engines: %v\n", err)
	}
}

// newDataPlane builds a fresh shared Kubernetes data-plane API server for a
// rebuild, applying the opt-in staged-lifecycle and multi-node settings. It
// returns nil when the data plane is disabled. The caller holds rebuildMu.
func (a *App) newDataPlane() *kubernetes.APIServer {
	if a.k8sBackend == nil {
		return nil
	}

	k8s := kubernetes.NewAPIServer()
	// Tell the data plane the address it is reachable on, so the
	// managed-Kubernetes control planes can advertise an endpoint that actually
	// answers. https, because the listener is served with a cert signed by the CA
	// DescribeCluster advertises.
	k8s.SetBaseURL("https://" + net.JoinHostPort(a.advertiseHost, a.k8sPort))

	// Opt-in staged Pod lifecycle: enable it on every cluster this data plane
	// registers, so the real-time ticker (started in Serve) can advance them.
	if a.cfg.K8sProgression {
		k8s.SetLifecycleProgression(true)
	}

	// Opt-in multi-node: seed N synthetic nodes per cluster (fixed at creation)
	// so the first-fit scheduler places Pods across them.
	if a.cfg.K8sNodes > 1 {
		k8s.SetNodeCount(a.cfg.K8sNodes)
	}

	return k8s
}

// swapFresh builds a fresh provider set and its handlers, swaps them in under
// the rebuild lock, and returns the set it displaced (for the caller to close
// outside the lock). Building first means a construction panic or error leaves
// the running set untouched (on error it returns the fresh set to close
// instead), and all providers in one reset share the single new Kubernetes
// data-plane and engine view.
func (a *App) swapFresh() (*providerSet, error) {
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	fresh := &providerSet{
		k8s:         a.newDataPlane(),
		targets:     make(map[string]seed.Target, len(a.sel)),
		snapTargets: make(map[string]persist.Services, len(a.sel)),
		discovery:   make(map[string]*resourcediscovery.Engine, len(a.sel)),
		engineSet:   newEngineSet(&a.engines),
	}

	opts := append(slices.Clone(a.baseOpts), fresh.engineSet.options()...)
	handlers := make(map[string]http.Handler, len(a.sel))
	// Each cloud registers how it verifies the Kubernetes tokens it issues.
	k8sVerifiers := &kubeserver.Verifiers{}

	for _, p := range a.sel {
		b, err := a.buildProvider(p, fresh.k8s, k8sVerifiers, opts)
		fresh.providers = append(fresh.providers, b.closers()...)

		if err != nil {
			return fresh, fmt.Errorf("build %s provider: %w", p, err)
		}

		handlers[p] = b.handler
		fresh.targets[p] = b.target

		// AWS state is per region, captured under "aws"/"aws@<region>" keys from
		// the mux at snapshot time, never as a single "aws" entry here.
		if b.snap != nil {
			fresh.snapTargets[p] = b.snap
		}

		if b.discovery != nil {
			fresh.discovery[p] = b.discovery
		}

		if b.engine != nil {
			fresh.netEngine = b.engine
		}

		if b.mux != nil {
			fresh.awsMux = b.mux
		}

		if b.bigtable != nil {
			fresh.gcpBigtable = b.bigtable
		}

		fresh.tickables = append(fresh.tickables, b.tickables...)
	}

	if a.k8sBackend != nil {
		// Wrap the data-plane handler in the state scope HERE, at the same point
		// the four cloud providers are wrapped, BEFORE the admin Control fronts it
		// in buildServers. The Kubernetes data plane is part of the persisted
		// surface, so a pure-kubectl mutation (which never touches a provider
		// port) must mark state dirty so scheduled/on-request saves catch it.
		// Wrapping here (not in buildServers) keeps admin/health probes (which
		// Control answers before reaching this backend) from dirtying an idle
		// emulator.
		a.k8sBackend.Swap(a.wrapListener(a.k8sHandler(fresh.k8s, k8sVerifiers), "kubernetes"))
	}

	for p, h := range handlers {
		a.backends[p].Swap(h)
	}

	old := a.providerSet
	a.providerSet = fresh

	return old, nil
}

// builtProvider is one freshly-constructed provider: its wire handler plus the
// cross-cutting hooks (seed target, snapshot services, discovery/topology
// engines, and the closer that stops its background work).
type builtProvider struct {
	handler   http.Handler
	target    seed.Target // raw mocks: seeding is never recorded or injected
	snap      persist.Services
	discovery *resourcediscovery.Engine // nil for oci and aws (aws cost fans out over the mux)
	engine    *topology.Engine          // non-nil only for aws (network topology, default region)
	provider  closer                    // nil for aws (the mux is the closer)
	bigtable  btdriver.Admin            // non-nil only for gcp (gRPC BigtableAdmin store)
	mux       *awsserver.RegionMux      // non-nil only for aws (per-region dispatch + enumeration)
	tickables []config.Tickable         // azure, gcp and oci; aws regions are ticked through the mux
}

// k8sHandler is the Kubernetes listener's handler: the data plane, behind the
// Kubernetes authenticate stage under EnforceAuth.
func (a *App) k8sHandler(k8s *kubernetes.APIServer, verifiers *kubeserver.Verifiers) http.Handler {
	if !a.cfg.EnforceAuth {
		return kubeserver.NewListener(k8s)
	}

	return kubeserver.NewGate(k8s, a.adminToken, verifiers).Server()
}

// k8sOnCloudPort sends the /k8s/ requests a cloud port receives to the
// Kubernetes authenticate stage under EnforceAuth, so a cluster takes the same
// credentials on every port. Left to the cloud's own gate, any credential of
// that cloud would reach every cluster. k8s is nil when the data plane is off.
func (a *App) k8sOnCloudPort(cloud http.Handler, k8s *kubernetes.APIServer, verifiers *kubeserver.Verifiers) http.Handler {
	if !a.cfg.EnforceAuth || k8s == nil {
		return cloud
	}

	gated := kubeserver.NewGate(k8s, a.adminToken, verifiers).Server()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, k8sPathPrefix) {
			gated.ServeHTTP(w, r)
			return
		}

		cloud.ServeHTTP(w, r)
	})
}

// k8sPathPrefix roots the Kubernetes data plane on every port: /k8s/<uid>/...
const k8sPathPrefix = "/k8s/"

// closers returns what b must close when it is swapped out or its build fails.
// The mux is the AWS closer: closing it cascades to every live region provider,
// so a reset stops the background work of every region, not just the default.
func (b *builtProvider) closers() []closer {
	var out []closer

	if b.provider != nil {
		out = append(out, b.provider)
	}

	if b.mux != nil {
		out = append(out, b.mux)
	}

	return out
}

// buildProvider constructs one provider and its hooks from opts, the base
// options plus the set's engine view. It shares the single new Kubernetes
// data-plane k8s across every provider in a rebuild, and the clouds that
// issue Kubernetes tokens register their verifier in k8sVerifiers. It fails
// when snapshot.Discover refuses the provider struct.
func (a *App) buildProvider(
	p string, k8s *kubernetes.APIServer, k8sVerifiers *kubeserver.Verifiers, opts []config.Option,
) (builtProvider, error) {
	switch p {
	case providerAWS:
		mux := a.buildAWSMux(k8s, k8sVerifiers, opts)
		base := mux.GetOrCreate("") // the default-region provider seeds seed/topology targets

		// AWS targets are discovered per live region at save time; check the
		// provider type once here so a bad tag fails the build.
		if _, _, err := snapshot.Discover(base); err != nil {
			return builtProvider{mux: mux}, err
		}

		return builtProvider{
			handler: a.wrapListener(a.k8sOnCloudPort(mux, k8s, k8sVerifiers), providerAWS),
			target: seed.Target{
				Storage: base.S3.Mock, Database: base.DynamoDB.Mock, Secrets: base.SecretsManager.Mock, Compute: base.EC2.Mock,
				IAM: base.IAM.Mock,
			},
			engine: topology.New(base.EC2, base.VPC, base.Route53),
			mux:    mux,
		}, nil
	case providerGCP:
		cloud := cloudemu.NewGCP(opts...)
		d := gcpserver.DriversFrom(cloud)
		d.AdminToken = a.adminToken
		d.K8sAPI = k8s
		d.K8sVerifiers = k8sVerifiers
		cloud.GKE.SetK8sAPI(k8s)

		snap, err := cloud.SnapshotServices()
		if err != nil {
			return builtProvider{provider: cloud}, err
		}

		return builtProvider{
			handler: a.wrapListener(a.k8sOnCloudPort(gcpserver.New(d), k8s, k8sVerifiers), providerGCP),
			target: seed.Target{
				Storage: cloud.GCS.Mock, Database: cloud.Firestore.Mock, Secrets: cloud.SecretManager.Mock, Compute: cloud.GCE.Mock,
			},
			snap:      snap,
			discovery: cloud.ResourceDiscovery,
			provider:  cloud,
			bigtable:  d.Bigtable,
			tickables: cloud.Tickables(),
		}, nil
	case providerAzure:
		// Azure subscriptions are GUIDs, unlike the 12-digit AWS account id.
		// Give the Azure provider its own subscription so resource ids and
		// Resource Graph scoping use a real Azure GUID (WithAccountID is
		// last-wins). Copy opts so the override never leaks into another
		// provider's option list.
		azureOpts := append(slices.Clone(opts), config.WithAccountID(a.cfg.AzureSubscription))
		cloud := cloudemu.NewAzure(azureOpts...)
		d := azureserver.DriversFrom(cloud)
		d.K8sAPI = k8s
		cloud.AKS.SetK8sAPI(k8s)
		cloud.ARO.SetK8sAPI(k8s)

		snap, err := cloud.SnapshotServices()
		if err != nil {
			return builtProvider{provider: cloud}, err
		}

		return builtProvider{
			handler: a.wrapListener(a.k8sOnCloudPort(azureserver.New(d), k8s, k8sVerifiers), providerAzure),
			target: seed.Target{
				Storage: cloud.BlobStorage.Mock, Database: cloud.CosmosDB.Mock, Secrets: cloud.KeyVault.Mock,
				Compute: cloud.VirtualMachines.Mock,
			},
			snap:      snap,
			discovery: cloud.ResourceDiscovery,
			provider:  cloud,
			tickables: cloud.Tickables(),
		}, nil
	case providerOCI:
		cloud := cloudemu.NewOCI(opts...)
		d := ociserver.DriversFrom(cloud)
		d.K8sAPI = k8s
		d.KMSEndpointDomain = a.cfg.OCIKMSEndpointDomain
		d.AdminToken = a.adminToken
		// OCI has no managed-Kubernetes service, so no SetK8sAPI here. Its
		// provider is closed like the others, which stops any background work.
		snap, err := cloud.SnapshotServices()
		if err != nil {
			return builtProvider{provider: cloud}, err
		}

		return builtProvider{
			handler: a.wrapListener(a.k8sOnCloudPort(ociserver.New(d), k8s, k8sVerifiers), providerOCI),
			target: seed.Target{
				Storage: cloud.ObjectStorage.Mock, Database: cloud.NoSQL.Mock,
				Secrets: cloud.Vault.Mock, Compute: cloud.Compute.Mock,
			},
			snap:      snap,
			provider:  cloud,
			tickables: cloud.Tickables(),
		}, nil
	}

	return builtProvider{}, nil
}

// buildAWSMux constructs the AWS region-dispatch mux: a base (default-region)
// provider owning the shared global services, plus a factory that builds a fresh
// regional provider (sharing those globals) for any other region on first
// touch. Every region's wire server is wired to the SAME shared Kubernetes data
// plane, STS session store, and cross-region cost/Resource-Explorer aggregator,
// so global state and account-wide inventory are consistent across regions.
func (a *App) buildAWSMux(k8s *kubernetes.APIServer, k8sVerifiers *kubeserver.Verifiers, opts []config.Option) *awsserver.RegionMux {
	var mux *awsserver.RegionMux

	b := newAWSBuild(k8s, opts, func() *awsserver.RegionMux { return mux })
	globals := b.base.Globals()

	// EKS clusters take `aws eks get-token` tokens signed by an IAM key or an STS
	// session. Registered here, not when a region is first built, so a restored
	// cluster takes them before any AWS call.
	if a.cfg.EnforceAuth {
		k8sVerifiers.Register(kubernetes.DistributionEKS,
			awsserver.EKSTokenVerifier(b.base.IAM, b.sts, b.base.AccountID, b.base.Clock))
	}

	newRegional := func(region string) awsserver.RegionEntry {
		prov := awsprovider.NewRegional(globals, append(slices.Clone(opts), config.WithRegion(region))...)
		// The control-plane EKS mock needs the data-plane reference separately from
		// the server's path routing, or it advertises the sentinel endpoint.
		prov.EKS.SetK8sAPI(k8s)

		return awsserver.RegionEntry{Server: b.server(prov), Provider: prov}
	}

	b.base.EKS.SetK8sAPI(k8s)
	mux = awsserver.NewRegionMux(b.base.Region, awsserver.RegionEntry{Server: b.server(b.base), Provider: b.base}, newRegional)

	return mux
}

// awsBuild is what every region of the AWS port is built from: the
// default-region provider, the STS session store every region shares and the
// function that wires one region's wire server.
type awsBuild struct {
	base   *awsprovider.Provider
	sts    *stssrv.SessionStore
	server func(*awsprovider.Provider) http.Handler
}

// newAWSBuild builds the default-region provider from opts and the shared
// pieces every region's wire server uses. mux returns the region mux once it exists; until
// then the cost and Resource Explorer aggregator reads the base engine only.
func newAWSBuild(k8s *kubernetes.APIServer, opts []config.Option, mux func() *awsserver.RegionMux) awsBuild {
	base := cloudemu.NewAWS(opts...)

	// One STS session store across every region: an ASIA credential minted in one
	// region verifies in another (real STS tokens are global).
	sharedSTS := stssrv.NewSessionStore(base.Clock)

	// One identity resolver too, so a session minted in one region resolves
	// to the same caller in every region. Identity lookups and the auth gate
	// read the raw IAM mock: they are not caller requests, so interceptors
	// never record, fail or throttle them.
	sharedIdentities := awsidentity.New(base.AccountID, base.IAM.Mock)

	// The aggregator fans cost / Resource-Explorer queries out over every live
	// region's engine, resolved at call time so newly-created regions are
	// included. Before the mux is assigned it falls back to the base engine.
	aggregator := awsserver.NewAggregatingInventory(func() []*resourcediscovery.Engine {
		m := mux()
		if m == nil {
			return []*resourcediscovery.Engine{base.ResourceDiscovery}
		}

		return m.LiveEngines()
	})

	// ROSA/OCM is a Red Hat cluster-manager REST surface hosted on the AWS
	// endpoint (rosa is AWS-only). OCM is one of the AWS global services, so
	// one handler serves every region, and it shares the data plane so
	// rosa-created clusters yield a working oc kubeconfig.
	base.OCM.SetK8sAPI(k8s)
	ocmHandler := ocmserver.New(base.OCM)

	return awsBuild{
		base: base,
		sts:  sharedSTS,
		server: func(prov *awsprovider.Provider) http.Handler {
			d := awsserver.DriversFrom(prov)
			d.K8sAPI = k8s
			d.OCM = ocmHandler
			d.STSSessions = sharedSTS
			d.Identities = sharedIdentities
			d.Authorizer = prov.IAM.Mock
			d.CostExplorer = aggregator
			d.ResourceExplorerLister = aggregator

			return awsserver.New(d)
		},
	}
}

// snapTargetsLocked returns the persist targets for every provider, expanding
// AWS into its per-region keys: "aws" for the shared global services (captured
// once) and "aws@<region>" for each live region's regional services. Both come
// from snapshot.Discover. The caller holds rebuildMu.
func (a *App) snapTargetsLocked() (map[string]persist.Services, error) {
	out := make(map[string]persist.Services, len(a.snapTargets)+len(a.sel))
	for k, v := range a.snapTargets {
		out[k] = v
	}

	if a.awsMux == nil {
		return out, nil
	}

	for region, prov := range a.awsMux.LiveProviders() {
		global, regional, err := snapshot.Discover(prov)
		if err != nil {
			return nil, err
		}

		out["aws@"+region] = regional
		// The global services are the same instances in every region, so capture
		// them once under "aws".
		out[providerAWS] = global
	}

	return out, nil
}

// awsRegionEnsure returns a factory that materializes the regional target for a
// snapshot "aws@<region>" key with no live provider yet, so a restore can bring
// back a region that was not touched since the last reset. Nil when AWS is not
// selected.
func (a *App) awsRegionEnsure() func(string) (persist.Services, bool, error) {
	if a.awsMux == nil {
		return nil
	}

	mux := a.awsMux

	return func(key string) (persist.Services, bool, error) {
		region, ok := strings.CutPrefix(key, "aws@")
		if !ok {
			return nil, false, nil
		}

		_, regional, err := snapshot.Discover(mux.GetOrCreate(region))
		if err != nil {
			return nil, false, err
		}

		return regional, true, nil
	}
}

// restoreSnapshot loads snap into the freshly-rebuilt providers, creating any AWS
// region present in the snapshot but not yet live, then restores the shared
// Kubernetes data plane. The caller has already Rebuild()'d to empty.
func (a *App) restoreSnapshot(ctx context.Context, snap *persist.Snapshot) error {
	a.rebuildMu.Lock()
	targets, err := a.snapTargetsLocked()
	ensure := a.awsRegionEnsure()
	k8s := a.k8s
	a.rebuildMu.Unlock()

	if err != nil {
		return err
	}

	if err := persist.RestoreAllWithFactory(ctx, snap, targets, ensure); err != nil {
		return err
	}

	return restoreKubernetes(ctx, snap, k8s)
}

// costEnginesLocked returns the discovery engines the cost endpoint prices,
// keyed by provider. AWS expands to every live region's engine so the estimate
// aggregates all regions; other providers contribute their single engine. The
// caller holds rebuildMu.
func (a *App) costEnginesLocked() map[string][]*resourcediscovery.Engine {
	out := make(map[string][]*resourcediscovery.Engine, len(a.discovery)+1)
	for prov, eng := range a.discovery {
		out[prov] = []*resourcediscovery.Engine{eng}
	}

	if a.awsMux != nil {
		out[providerAWS] = a.awsMux.LiveEngines()
	}

	return out
}

// closeProviders closes each provider best-effort, stopping its background
// work. It runs after the swap (or after the shutdown snapshot), never before,
// and never aborts on an error: a failed close is logged, not fatal. It takes
// exportMu for write so it blocks until any in-flight export (flusher save or
// admin snapshot) that may still be reading these providers has finished.
func (a *App) closeProviders(providers []closer) {
	a.exportMu.Lock()
	defer a.exportMu.Unlock()

	for _, p := range providers {
		if err := p.Close(); err != nil {
			fmt.Fprintf(a.out, "warning: closing provider engines: %v\n", err)
		}
	}
}

// seedFor applies a fixture body to a provider's current drivers, inside a
// write scope like a request. It shares rebuildMu with reset so a seed and a
// reset can't run against each other's half-built state.
func (a *App) seedFor(provider string) func(context.Context, []byte) (int, error) {
	return func(ctx context.Context, fixture []byte) (int, error) {
		f, err := seed.Load(fixture)
		if err != nil {
			return 0, err
		}
		// Read the current Target under the lock, but run Apply outside it: a
		// large fixture (especially with --latency) must not hold the shared
		// reset mutex for its whole duration.
		a.rebuildMu.Lock()
		t := a.targets[provider]
		a.rebuildMu.Unlock()

		// WithoutCancel keeps a seed running to the end when the client goes
		// away, as it did before it had a scope.
		ctx, exit := a.gate.EnterContext(context.WithoutCancel(ctx), "seed "+provider)
		defer exit()

		if err := seed.Apply(ctx, f, t); err != nil {
			return 0, err
		}

		return f.ResourceCount(), nil
	}
}

// snapshot captures current state as JSON. It acts on the whole emulator, like
// reset, so a call to any provider port covers every provider.
func (a *App) snapshot() ([]byte, error) {
	// Same export read-guard as the flusher save: a concurrent reset must not tear
	// down the providers this export reads (see exportMu).
	a.exportMu.RLock()
	defer a.exportMu.RUnlock()

	// Capture provider targets AND the Kubernetes data plane in one rebuildMu
	// section (see the flusher save's note); exportSnapshot enforces the
	// providers-before-Kubernetes ordering, shared with the flusher path so the
	// two never drift.
	a.rebuildMu.Lock()
	cur, err := a.snapTargetsLocked()
	k8s := a.k8s
	a.rebuildMu.Unlock()

	if err != nil {
		return nil, err
	}

	snap, err := exportSnapshot(context.Background(), cur, k8s, true)
	if err != nil {
		return nil, err
	}

	return json.MarshalIndent(snap, "", "  ")
}

// restore rebuilds to empty then loads the posted state. The load is destructive
// (reset semantics): rebuild wipes to empty first, so a RestoreAll that fails
// partway leaves an empty store, not a half-old/half-new mix, acceptable for a
// local emulator. The rebuild also Close()es the about-to-be-wiped providers,
// reaping their engines.
func (a *App) restore(body []byte) error {
	snap, err := persist.Decode(body)
	if err != nil {
		return err
	}

	// Wipe to empty before loading.
	if err := a.replaceProviders(); err != nil {
		return err
	}

	// restoreSnapshot captures the post-Rebuild targets under rebuildMu, creates
	// any AWS region present in the snapshot but not yet live, restores every
	// provider, and then the shared Kubernetes data plane against the SAME
	// APIServer instance the fresh providers were wired to.
	if err := a.restoreSnapshot(context.Background(), &snap); err != nil {
		return err
	}

	// Mark dirty so a restore-then-crash with no subsequent provider request
	// still persists the freshly-restored state on the next tick/final save.
	a.markDirty()

	return nil
}

// extraHandler serves the control-plane endpoints that plug into admin: network
// reachability (/net/*, AWS-only, needs the topology engine) and cost estimation
// (/cost, all providers, needs the discovery engines).
func (a *App) extraHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.TrimPrefix(r.URL.Path, admin.Prefix) {
		case "net/can-connect", "net/trace":
			a.rebuildMu.Lock()
			eng := a.netEngine
			a.rebuildMu.Unlock()

			if eng == nil {
				writeNetErr(w, http.StatusServiceUnavailable, "network topology requires the aws provider")

				return
			}

			if strings.HasSuffix(r.URL.Path, "trace") {
				serveTrace(w, r, eng)
			} else {
				serveCanConnect(w, r, eng)
			}
		case "cost":
			a.rebuildMu.Lock()
			ds := a.costEnginesLocked()
			a.rebuildMu.Unlock()

			serveCost(w, r, ds)
		case cognitoCodesPath:
			a.serveCognitoCodes(w, r)
		default:
			if strings.HasPrefix(strings.TrimPrefix(r.URL.Path, admin.Prefix), timeTravelPrefix) {
				a.serveTimeTravel(w, r)

				return
			}

			writeNetErr(w, http.StatusNotFound, "unknown control endpoint")
		}
	})
}

// handlerFor fronts a backend with the /_cloudemu control plane. With the admin
// API off the backend serves directly. seedFn may be nil (e.g. the Kubernetes
// port), which disables the seed endpoint.
func (a *App) handlerFor(b *admin.Backend, seedFn func(context.Context, []byte) (int, error)) http.Handler {
	if !a.cfg.Admin {
		return b
	}

	reset := a.Rebuild
	// The admin plane bypasses the state scope of requests (it dispatches inside
	// Control before reaching the wrapped backend), so the three mutating admin
	// ops must mark dirty themselves: reset and seed here, restore inside
	// App.restore. Missing any of these means a mutate-then-crash silently loses
	// the change. restore marks dirty on its own; wrap only reset and seed.
	if a.cfg.Persist {
		reset = func() error {
			if err := a.Rebuild(); err != nil {
				return err
			}

			a.markDirty()

			return nil
		}

		if seedFn != nil {
			inner := seedFn
			seedFn = func(ctx context.Context, fixture []byte) (int, error) {
				n, err := inner(ctx, fixture)
				if err == nil {
					a.markDirty()
				}

				return n, err
			}
		}
	}

	c := admin.NewControl(b, reset, seedFn, a.snapshot, a.restore, a.extraHandler())
	c.RequireToken(a.adminToken)
	c.SetHealthCheck(a.flusher.health)
	c.SetFaults(a.injector, a.chaos)

	return c
}

// Serve binds every listener, starts serving, and blocks until ctx is canceled
// or a listener fails fatally. On cancellation it gracefully shuts the servers
// down, writes the persistence snapshot (if enabled), then closes the live
// providers.
func (a *App) Serve(ctx context.Context) error {
	servers, eps, err := a.buildServers()
	if err != nil {
		return err
	}

	if err := eps.matchServers(servers); err != nil {
		return err
	}

	listeners, err := bindListeners(servers)
	if err != nil {
		return err
	}

	errCh := serveAll(servers, listeners)

	// Start the background persistence flusher once the listeners are live, so
	// scheduled/on-request saves run for the whole serving lifetime.
	a.flusher.Start()

	// Start the background ticks. Like the flusher, they are started here and
	// stopped in shutdown.
	a.ticker.start()

	if !a.cfg.Quiet {
		printBanner(a.out, &eps, a.cfg.Admin, a.persistBanner())
	}

	if err := a.writeAzureCert(servers); err != nil {
		return fmt.Errorf("write Azure certificate file: %w", err)
	}

	if a.cfg.EndpointsFile != "" {
		if err := eps.writeFile(a.cfg.EndpointsFile); err != nil {
			return fmt.Errorf("write endpoints file: %w", err)
		}
	}

	select {
	case err := <-errCh:
		// A listener failed fatally. Still tear down cleanly: stop the flusher
		// (final save + drain) and close the providers, so the goroutine and any
		// real engines aren't leaked; then surface the original serve error, not
		// the shutdown error.
		_ = a.shutdown(servers)

		return err
	case <-ctx.Done():
		if !a.cfg.Quiet {
			fmt.Fprintln(a.out, "\nshutting down…")
		}
	}

	return a.shutdown(servers)
}

// writeAzureCert writes the Azure listener's certificate to AzureCertFile,
// when both are there.
func (a *App) writeAzureCert(servers []listenerServer) error {
	if a.cfg.AzureCertFile == "" {
		return nil
	}

	for _, s := range servers {
		hs, ok := s.(*httpServer)
		if !ok || hs.label != providerAzure || hs.srv.TLSConfig == nil || len(hs.srv.TLSConfig.Certificates) == 0 {
			continue
		}

		return writeCertFile(a.cfg.AzureCertFile, hs.srv.TLSConfig.Certificates[0].Certificate)
	}

	return nil
}

// buildServers assembles the per-provider (and Kubernetes) HTTP servers and the
// endpoint set advertised to clients.
func (a *App) buildServers() ([]listenerServer, endpointSet, error) {
	var servers []listenerServer

	eps := endpointSet{}

	for _, p := range a.sel {
		var (
			addr   string
			tlsCfg *tls.Config
			isTLS  bool
		)

		switch p {
		case providerAWS:
			addr = net.JoinHostPort(a.cfg.Host, a.cfg.Ports[providerAWS])
			eps.AWS = fmt.Sprintf("http://%s", addr)
		case providerGCP:
			addr = net.JoinHostPort(a.cfg.Host, a.cfg.Ports[providerGCP])
			eps.GCP = fmt.Sprintf("http://%s", addr)
		case providerOCI:
			addr = net.JoinHostPort(a.cfg.Host, a.cfg.Ports[providerOCI])
			eps.OCI = fmt.Sprintf("http://%s", addr)
		case providerAzure:
			addr = net.JoinHostPort(a.cfg.Host, a.cfg.Ports[providerAzure])

			var err error

			if tlsCfg, err = tlsConfig(&a.cfg, addr); err != nil {
				return nil, eps, fmt.Errorf("azure TLS: %w", err)
			}

			isTLS = true
			eps.Azure = fmt.Sprintf("https://%s", addr)
		}

		servers = append(servers, &httpServer{
			label: p,
			srv: withShutdown(&http.Server{
				Addr:              addr,
				Handler:           a.handlerFor(a.backends[p], a.seedFor(p)),
				TLSConfig:         tlsCfg,
				ReadHeaderTimeout: serverReadHeaderTimeout,
			}),
			tls: isTLS,
		})
	}

	if a.k8sBackend != nil {
		addr := net.JoinHostPort(a.cfg.Host, a.k8sPort)

		// The cert must certify the advertised host (what clients dial), plus the
		// loopback names, plus any extra --tls-host SANs. k8s uses its own eksprov
		// cert; the --tls-cert override applies only to the Azure listener.
		k8sTLS, err := eksprov.ServingTLSConfig(k8sCertHosts(a.advertiseHost, a.cfg.TLSHosts))
		if err != nil {
			return nil, eps, fmt.Errorf("kubernetes data-plane TLS: %w", err)
		}

		servers = append(servers, &httpServer{
			label: "kubernetes",
			srv: &http.Server{
				Addr:              addr,
				Handler:           a.handlerFor(a.k8sBackend, nil),
				TLSConfig:         k8sTLS,
				ReadHeaderTimeout: serverReadHeaderTimeout,
			},
			tls: true,
		})
		// Show the reachable (advertised) endpoint, not the bind address.
		eps.Kubernetes = fmt.Sprintf("https://%s", net.JoinHostPort(a.advertiseHost, a.k8sPort))
	}

	// Optional GCP gRPC transport on its own TCP port (off unless the port is
	// set), served beside the REST endpoints. It carries only the health and
	// reflection services for now; the foundation the emulator-env-var gRPC
	// services (BIGTABLE_EMULATOR_HOST etc.) are layered on next.
	if a.cfg.GCPGRPCPort != "" {
		addr := net.JoinHostPort(a.cfg.Host, a.cfg.GCPGRPCPort)
		gs := cgrpc.New(grpc.ChainUnaryInterceptor(a.scopeUnary), grpc.ChainStreamInterceptor(a.scopeStream))
		a.registerGRPCServices(gs)
		servers = append(servers, &grpcServer{label: "gcp_grpc", bind: addr, srv: gs})
		eps.GCPGRPC = addr
	}

	return servers, eps, nil
}

// registerGRPCServices layers the emulator-env-var gRPC services onto the
// transport foundation. The Bigtable Admin surface (dialed via
// BIGTABLE_EMULATOR_HOST by the cloud.google.com/go/bigtable admin clients and
// the terraform google provider) is registered only when the GCP provider is
// selected, delegating to the very store the GCP REST handler uses so both wire
// surfaces share one backend. Each registered service is marked SERVING.
func (a *App) registerGRPCServices(gs *cgrpc.Server) {
	if !slices.Contains(a.sel, providerGCP) {
		return
	}

	for _, name := range bigtableadmingrpc.Register(gs, a.currentBigtableAdmin) {
		gs.SetServingStatus(name, healthpb.HealthCheckResponse_SERVING)
	}
}

// currentBigtableAdmin returns the live GCP bigtable Admin store under the
// rebuild lock, so the gRPC servers follow a reset/restore swap to the fresh
// store instead of holding a stale reference.
func (a *App) currentBigtableAdmin() btdriver.Admin {
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	return a.gcpBigtable
}

// shutdown gracefully stops the servers, writes the persistence snapshot after
// they are quiescent (so no in-flight request can mutate state mid-read), and
// only then closes the live providers and the engines: engines must stay
// readable through the snapshot.
func (a *App) shutdown(servers []listenerServer) error {
	ctx, cancel := context.WithTimeout(context.Background(), a.shutdownTimeout())
	defer cancel()

	var shutErr error
	for _, s := range servers {
		if err := s.shutdown(ctx); err != nil && shutErr == nil {
			shutErr = err
		}
	}

	// Persist the recorded cassette once the servers are quiescent, so no
	// in-flight request can still be appending an interaction mid-write. A no-op
	// unless --vcr=record.
	if a.vcr != nil {
		if err := a.vcr.Flush(); err != nil {
			fmt.Fprintf(a.out, "warning: saving vcr cassette: %v\n", err)
		}
	}

	// The flusher owns every automatic save: Stop drains any in-flight periodic
	// save, then performs the single deterministic final save (unless the
	// strategy is manual). This replaces the old unconditional shutdown snapshot,
	// so manual genuinely never saves and no stale tick can rename over the final
	// write. The final save runs while the providers are still live (closed
	// below), keeping the engines readable through the export.
	// Stop the ticks first so none can change state after the final save.
	a.ticker.stop()
	a.warnBusyWriters()

	if err := a.flusher.Stop(ctx); err != nil && shutErr == nil {
		shutErr = err
	}

	a.rebuildMu.Lock()
	cur := a.providerSet
	a.rebuildMu.Unlock()
	a.closeProviders(cur.providers)
	a.closeEngines(ctx, cur.engineSet)

	return shutErr
}

// newTicker builds the background tick scheduler. The Kubernetes entry runs
// whenever the data plane is on: the staged Pod lifecycle and CronJobs inside
// it stay gated on --k8s-progression, but NoExecute taint-eviction expiry is
// always on. The services entry runs
// on TickInterval. Both sources read the current state on each tick, since a
// reset swaps it. Ticks use the providers' clock, which is real time unless
// BaseOptions sets one.
func (a *App) newTicker() *scheduler {
	o := config.NewOptions(a.baseOpts...)
	s := newScheduler(o.Clock, o.StateGate, a.markDirty)

	if a.k8sBackend != nil {
		interval := a.cfg.K8sProgressionInterval
		if interval <= 0 {
			interval = defaultK8sProgressionInterval
		}

		s.add(interval, a.k8sTickables)
	}

	s.add(a.cfg.TickInterval, a.serviceTickables)

	return s
}

// k8sTickables returns the current data plane as a Tickable.
func (a *App) k8sTickables() []config.Tickable {
	a.rebuildMu.Lock()
	k8s := a.k8s
	a.rebuildMu.Unlock()

	if k8s == nil {
		return nil
	}

	return []config.Tickable{tickFunc(func(ctx context.Context, _ time.Time) bool { return k8s.TickAll(ctx) })}
}

// serviceTickables returns the Tickables of the Azure, GCP and OCI providers
// and of every live AWS region, each once, in the order one tick runs them.
func (a *App) serviceTickables() []config.Tickable {
	a.rebuildMu.Lock()
	mux := a.awsMux
	lists := [][]config.Tickable{a.tickables}
	a.rebuildMu.Unlock()

	if mux != nil {
		for _, prov := range mux.LiveProviders() {
			lists = append(lists, prov.Tickables())
		}
	}

	return lifecycle.Ticks(lists...)
}

// listenerServer is one endpoint's serve/shutdown lifecycle, independent of the
// wire protocol behind it. The HTTP endpoints (httpServer) and the optional gRPC
// endpoint (grpcServer) both implement it, so bindListeners/serveAll/shutdown
// drive every endpoint uniformly on its own TCP port. A clean shutdown must be
// reported by serve() as nil (or, for HTTP, http.ErrServerClosed) so the serve
// loop never treats an ordinary stop as a fatal error.
type listenerServer interface {
	name() string // key of its endpoint in endpointSet, also used in bind/serve error messages
	addr() string // host:port to bind
	serve(net.Listener) error
	shutdown(context.Context) error
}

// httpServer adapts the existing *http.Server path to listenerServer. It carries
// the exact bind/serve/shutdown behavior the emulator has always used (TLS
// endpoints ServeTLS with the cert already in the server's TLSConfig, plain ones
// Serve), so wrapping it here changes nothing observable.
type httpServer struct {
	label string
	srv   *http.Server
	tls   bool
}

func (h *httpServer) name() string { return h.label }
func (h *httpServer) addr() string { return h.srv.Addr }

func (h *httpServer) serve(ln net.Listener) error {
	if h.tls {
		return h.srv.ServeTLS(ln, "", "")
	}

	return h.srv.Serve(ln)
}

func (h *httpServer) shutdown(ctx context.Context) error { return h.srv.Shutdown(ctx) }

// withShutdown gives every request srv serves a wire.Shutdown context that
// ends the moment srv.Shutdown begins, so long-lived responses (Kinesis
// SubscribeToShard event streams) end promptly rather than holding a graceful
// shutdown open until its timeout. Ordinary requests are unaffected: the
// request context itself is not canceled.
func withShutdown(srv *http.Server) *http.Server {
	shutdown, begin := context.WithCancel(context.Background())
	srv.BaseContext = func(net.Listener) context.Context { return wire.WithShutdown(context.Background(), shutdown) }
	srv.RegisterOnShutdown(begin)

	return srv
}

// grpcServer adapts the server/grpc transport wrapper to listenerServer, so the
// optional gRPC endpoint binds and drains through the same loop as the HTTP
// ones. Its serve() already maps a clean stop to nil (see server/grpc).
type grpcServer struct {
	label string
	bind  string
	srv   *cgrpc.Server
}

func (g *grpcServer) name() string                       { return g.label }
func (g *grpcServer) addr() string                       { return g.bind }
func (g *grpcServer) serve(ln net.Listener) error        { return g.srv.Serve(ln) }
func (g *grpcServer) shutdown(ctx context.Context) error { return g.srv.Shutdown(ctx) }

// bindListeners binds every listener up front so a port clash fails fast, before
// a banner promises endpoints that never came up. A partial failure closes the
// listeners already opened.
func bindListeners(servers []listenerServer) ([]net.Listener, error) {
	listeners := make([]net.Listener, len(servers))

	var lc net.ListenConfig

	for i, s := range servers {
		ln, err := lc.Listen(context.Background(), "tcp", s.addr())
		if err != nil {
			for _, l := range listeners[:i] {
				l.Close()
			}

			return nil, fmt.Errorf("bind %s (%s): %w", s.name(), s.addr(), err)
		}

		listeners[i] = ln
	}

	return listeners, nil
}

// serveAll starts every bound listener in its own goroutine and returns a
// channel reporting the first fatal serve error.
func serveAll(servers []listenerServer, listeners []net.Listener) <-chan error {
	errCh := make(chan error, len(servers))

	for i, s := range servers {
		ln := listeners[i]

		go func() {
			if err := s.serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("%s: %w", s.name(), err)
			}
		}()
	}

	return errCh
}

// dangerWarning returns the non-loopback admin warning, or "" when it doesn't
// apply. reset wipes all state and snapshot dumps it (secrets included), so an
// open admin control plane reachable off the loopback is called out. Under
// --enforce-auth the plane needs the admin token, so there is nothing to warn
// about.
func dangerWarning(cfg *Config) string {
	if !cfg.Admin || cfg.EnforceAuth || isLoopbackHost(cfg.Host) {
		return ""
	}

	return fmt.Sprintf(
		"warning: --admin control plane is reachable on non-loopback host %q: "+
			"POST /_cloudemu/reset wipes all state, and GET /_cloudemu/snapshot dumps "+
			"all emulated state (including secret values) to any caller; "+
			"pass --enforce-auth to require an admin token, or --admin=false to disable it",
		cfg.Host)
}
