// Package oci provides OCI mock provider factories.
package oci

import (
	"maps"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	computeprovider "github.com/stackshy/cloudemu/v2/providers/oci/compute"
	"github.com/stackshy/cloudemu/v2/providers/oci/identity"
	logprovider "github.com/stackshy/cloudemu/v2/providers/oci/logging"
	"github.com/stackshy/cloudemu/v2/providers/oci/monitoring"
	"github.com/stackshy/cloudemu/v2/providers/oci/nosql"
	notifprovider "github.com/stackshy/cloudemu/v2/providers/oci/notifications"
	"github.com/stackshy/cloudemu/v2/providers/oci/objectstorage"
	vaultprovider "github.com/stackshy/cloudemu/v2/providers/oci/vault"
	vcnprovider "github.com/stackshy/cloudemu/v2/providers/oci/vcn"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/scope"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// operationsPerCompartment caps the finished work requests of one compartment.
const operationsPerCompartment = 1000

// Provider holds all OCI services. An implemented service is its API: every
// driver call made through it runs the provider's interceptor chain. A
// service not yet implemented is a driver interface that stays nil.
type Provider struct {
	ObjectStorage     *objectstorage.API   `snapshot:"objectstorage"`
	Compute           *computeprovider.API `snapshot:"compute"`
	NoSQL             *nosql.API           `snapshot:"nosql"`
	Functions         serverlessdriver.Serverless
	VCN               *vcnprovider.API `snapshot:"vcn"`
	Monitoring        *monitoring.API  `snapshot:"monitoring"`
	Identity          *identity.API    `snapshot:"identity"`
	DNS               dnsdriver.DNS
	LoadBalancer      lbdriver.LoadBalancer
	Queue             mqdriver.MessageQueue
	Cache             cachedriver.Cache
	Vault             *vaultprovider.API `snapshot:"vault"`
	Logging           *logprovider.API   `snapshot:"logging"`
	Notifications     *notifprovider.API `snapshot:"notifications"`
	ContainerRegistry crdriver.ContainerRegistry
	Events            ebdriver.EventBus
	Database          rdbdriver.RelationalDB

	ResourceDiscovery *resourcediscovery.Engine

	// Operations keeps the work requests, one registry for every OCI service.
	Operations *operations.API `snapshot:"operations"`

	// Identity this provider was created with, so callers (e.g. a standalone
	// server) can wire them without re-reading the options.
	TenancyOCID   string
	CompartmentID string
	Realm         string
	Region        string

	// EnforceAuth mirrors config.Options.EnforceAuth: the OCI wire server then
	// requires a request signature from a known API key.
	EnforceAuth bool
	// Clock is the provider clock, which the wire server checks signature
	// dates against.
	Clock config.Clock
}

// New creates a new OCI provider with all implemented services. The mocks
// are wired to one another directly, so a call one service makes to another
// never runs the interceptor chain.
func New(opts ...config.Option) *Provider {
	o := config.NewOptions(opts...)

	// One registry keeps the work requests of the whole provider, in the
	// compartment each is listed in. The chain records every marked method
	// in it.
	ops := operations.New(o.Clock, operations.Limits{PerParent: operationsPerCompartment})
	chain := intercept.New(o, "oci", intercept.WithOperations(ops))

	// Built in this order so generated ids stay as they were.
	identityMock := identity.New(o)
	objectStorageMock := objectstorage.New(o)
	vcnMock := vcnprovider.New(o)
	computeMock := computeprovider.New(o)
	notificationsMock := notifprovider.New(o)
	nosqlMock := nosql.New(o)
	vaultMock := vaultprovider.New(o)
	monitoringMock := monitoring.New(o)
	loggingMock := logprovider.New(o)

	p := &Provider{
		ObjectStorage: objectstorage.NewAPI(objectStorageMock, chain, "objectstorage"),
		Compute:       computeprovider.NewAPI(computeMock, chain, "compute"),
		NoSQL:         nosql.NewAPI(nosqlMock, chain, "nosql"),
		VCN:           vcnprovider.NewAPI(vcnMock, chain, "vcn"),
		Monitoring:    monitoring.NewAPI(monitoringMock, chain, "monitoring"),
		Identity:      identity.NewAPI(identityMock, chain, "identity"),
		Vault:         vaultprovider.NewAPI(vaultMock, chain, "vault"),
		Logging:       logprovider.NewAPI(loggingMock, chain, "logging"),
		Notifications: notifprovider.NewAPI(notificationsMock, chain, "notifications"),
		Operations:    operations.NewAPI(ops, chain, "operations"),
		TenancyOCID:   o.TenancyOCID,
		CompartmentID: o.CompartmentID,
		Realm:         o.Realm,
		Region:        o.OCIRegion(),
		EnforceAuth:   o.EnforceAuth,
		Clock:         o.Clock,
	}

	// Launching an instance creates a VNIC in a VCN subnet rather than
	// modeling an interface of its own.
	p.Compute.SetNetworking(vcnMock)

	// What a service keeps in a compartment blocks the compartment's delete.
	for _, h := range []scope.Holder{
		objectStorageMock, vcnMock, computeMock, notificationsMock, nosqlMock, vaultMock, monitoringMock, loggingMock,
	} {
		identityMock.AddHolder(h)
	}

	// Every metric-producing service reports to the monitoring service.
	p.ObjectStorage.SetMonitoring(monitoringMock)
	p.Compute.SetMonitoring(monitoringMock)
	p.NoSQL.SetMonitoring(monitoringMock)
	p.Logging.SetMonitoring(monitoringMock)
	p.Notifications.SetMonitoring(monitoringMock)

	p.ResourceDiscovery = resourcediscovery.New(
		resourcediscovery.ProviderOCI, p.CompartmentID, p.Region,
		&resourcediscovery.Drivers{
			Compute:    computeMock,
			Networking: vcnMock,
			Storage:    objectStorageMock,
			Database:   nosqlMock,
		},
	).Intercepted(chain, "resourcesearch")

	return p
}

// Tickables returns the services that do time-driven work, found by
// lifecycle.Discover, in the order one tick runs them: the monitoring service
// after the services that publish metrics (see config.TickPhaser). The serve
// background ticker calls each one on its interval.
func (p *Provider) Tickables() []config.Tickable {
	return lifecycle.Ticks(lifecycle.Discover(p).Tickables)
}

// Close stops the background work of every service, found by
// lifecycle.Discover like the snapshot services. A reset, a restore and
// shutdown call it on the provider they replace. It is safe to call more than
// once.
func (p *Provider) Close() error {
	return lifecycle.CloseAll(lifecycle.Discover(p).Closers)
}

// SnapshotServices returns every service the provider snapshots, keyed by the
// snapshot tag on its field.
func (p *Provider) SnapshotServices() (snapshot.Services, error) {
	global, regional, err := snapshot.Discover(p)
	if err != nil {
		return nil, err
	}

	maps.Copy(regional, global)

	return regional, nil
}
