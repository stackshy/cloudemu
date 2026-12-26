// Package oci assembles CloudEmu's OCI-compatible HTTP server.
//
// New takes a Drivers bundle and returns a *server.Server preloaded with the
// handler for each non-nil driver. Consumers that want a single service can
// skip this package and register the handler directly on their own
// server.Server.
package oci

import (
	"context"
	"fmt"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/oci/compute"
	"github.com/stackshy/cloudemu/v2/server/oci/identity"
	ocilogging "github.com/stackshy/cloudemu/v2/server/oci/logging"
	"github.com/stackshy/cloudemu/v2/server/oci/monitoring"
	"github.com/stackshy/cloudemu/v2/server/oci/nosql"
	"github.com/stackshy/cloudemu/v2/server/oci/notifications"
	"github.com/stackshy/cloudemu/v2/server/oci/objectstorage"
	"github.com/stackshy/cloudemu/v2/server/oci/vault"
	"github.com/stackshy/cloudemu/v2/server/oci/vcn"
	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Drivers bundles the driver interfaces the OCI server can expose.
type Drivers struct {
	ObjectStorage     storagedriver.Bucket
	Compute           computedriver.Compute
	NoSQL             dbdriver.Database
	Functions         serverlessdriver.Serverless
	VCN               netdriver.Networking
	Monitoring        mondriver.Monitoring
	Identity          iamdriver.IAM
	DNS               dnsdriver.DNS
	LoadBalancer      lbdriver.LoadBalancer
	Queue             mqdriver.MessageQueue
	Cache             cachedriver.Cache
	Vault             secretsdriver.Secrets
	Logging           logdriver.Logging
	Notifications     notifdriver.Notification
	ContainerRegistry crdriver.ContainerRegistry
	Events            ebdriver.EventBus
	Database          rdbdriver.RelationalDB
	// K8sAPI is the shared in-memory Kubernetes data-plane API server, shared
	// with the AWS, Azure and GCP bundles so a kubeconfig issued by any
	// control plane reaches the same backend. Leave nil to disable it.
	K8sAPI *kubernetes.APIServer
	// ResourceDiscovery backs OCI Resource Search. Leave nil to omit it.
	ResourceDiscovery *resourcediscovery.Engine
	// WorkRequests backs the shared work request poller. New creates one when
	// it is nil, so handlers can always record asynchronous operations.
	WorkRequests *workrequest.Store

	TenancyOCID   string
	CompartmentID string
	Realm         string
	Region        string

	// KMSEndpointDomain opts a vault's KMS endpoints in to per-vault hosts
	// under this domain. Empty keeps them on the emulator's own address.
	KMSEndpointDomain string

	// EnforceAuth turns on OCI request authentication: every request needs a
	// request signature made with an API key a user holds (UploadApiKey), or
	// AdminToken as a bearer token, and the rest get 401 NotAuthenticated.
	// Identity must then implement iam driver.OCIAPIKeys, or New panics.
	EnforceAuth bool
	// AdminToken is the bearer token that bootstraps the first user and API
	// key under EnforceAuth. Empty leaves signatures as the only way in.
	AdminToken string
	// Clock is the provider's clock: work request times and the date a
	// signature covers follow it. Nil uses the default clock of
	// config.NewOptions.
	Clock config.Clock
}

// New returns a server that speaks OCI's REST JSON wire protocol for every
// non-nil driver in d.
//
//nolint:gocritic // Drivers is all interface fields; the bundle is passed by value like the other providers'.
func New(d Drivers) *server.Server {
	return assemble(d)
}

// assemble builds the server from d. A nil d.Clock (hand-built Drivers)
// becomes the default clock here, the only default, and a nil d.WorkRequests
// a store on d's identity and clock.
//
//nolint:gocritic // by-value Drivers like New.
func assemble(d Drivers) *server.Server {
	opts := config.NewOptions(d.options()...)
	d.Clock = opts.Clock

	if d.WorkRequests == nil {
		d.WorkRequests = workrequest.New(opts)
	}

	srv := server.MustNew(server.Gates{Cloud: "oci"}, handlers(d)...)
	srv.SetNotImplemented(ocirest.OCI.WriteNotImplemented)

	if d.EnforceAuth {
		keys, ok := d.Identity.(iamdriver.OCIAPIKeys)
		if !ok {
			panic(fmt.Sprintf("oci: EnforceAuth needs Drivers.Identity (%T) to implement iam driver.OCIAPIKeys to verify signatures", d.Identity))
		}

		srv.SetPreDispatch(newAuthGate(keys, d.AdminToken, d.Clock))
	}

	return srv
}

// handlers returns the OCI handlers for every non-nil driver in d, in
// dispatch order. d.WorkRequests must be set.
//
//nolint:gocritic,gocyclo // Drivers is all interface fields, passed by value like New's; one if-per-driver grows with the bundle.
func handlers(d Drivers) []server.Handler {
	checker := compartmentChecker(d.Identity)

	// First so it owns every work request poll uniformly, rather than a
	// service handler greedily claiming polls it did not create.
	hs := []server.Handler{workrequest.NewHandler(d.WorkRequests)}

	if d.Identity != nil {
		hs = append(hs, identity.New(d.Identity, d.WorkRequests))
	}

	if d.Monitoring != nil {
		hs = append(hs, monitoring.New(d.Monitoring))
	}

	if d.Logging != nil {
		logHandler := ocilogging.New(d.Logging, d.WorkRequests)
		logHandler.SetCompartmentChecker(checker)

		hs = append(hs, logHandler)
	}

	if d.ObjectStorage != nil {
		osHandler := objectstorage.New(d.ObjectStorage, d.WorkRequests)
		osHandler.SetCompartmentChecker(checker)

		hs = append(hs, osHandler)
	}

	if d.VCN != nil {
		vcnHandler := vcn.New(d.VCN, d.WorkRequests)
		vcnHandler.SetCompartmentChecker(checker)

		hs = append(hs, vcnHandler)
	}

	// Compute shares VCN's /20160918 prefix; the two claim disjoint collections.
	if d.Compute != nil {
		computeHandler := compute.New(d.Compute, d.WorkRequests)
		computeHandler.SetCompartmentChecker(checker)

		hs = append(hs, computeHandler)
	}

	if d.Notifications != nil {
		notifHandler := notifications.New(d.Notifications, d.WorkRequests)
		notifHandler.SetCompartmentChecker(checker)

		hs = append(hs, notifHandler)
	}

	if d.NoSQL != nil {
		nosqlHandler := nosql.New(d.NoSQL, d.WorkRequests)
		nosqlHandler.SetCompartmentChecker(checker)

		hs = append(hs, nosqlHandler)
	}

	if d.Vault != nil {
		vaultHandler := vault.New(d.Vault, d.WorkRequests)
		vaultHandler.SetEndpointDomain(d.KMSEndpointDomain)
		vaultHandler.SetCompartmentChecker(checker)

		hs = append(hs, vaultHandler)
	}

	// Kubernetes data-plane API. It serves /k8s/{uid}/..., disjoint from every
	// other OCI path, as on the AWS, Azure and GCP ports.
	if d.K8sAPI != nil {
		hs = append(hs, k8sserver.New(d.K8sAPI))
	}

	return hs
}

// compartmentChecker reports whether a compartment exists in the wired
// Identity service, or is nil when there is none to ask, which handlers take
// as "skip the check".
func compartmentChecker(id iamdriver.IAM) func(string) bool {
	comps, ok := id.(identity.Compartments)
	if !ok {
		return nil
	}

	return func(compartmentID string) bool {
		_, err := comps.GetCompartment(context.Background(), compartmentID)

		return err == nil
	}
}

// options turns the bundle's clock and identity fields into config options,
// skipping empty ones so they keep their defaults.
//
//nolint:gocritic // matches New's by-value Drivers.
func (d Drivers) options() []config.Option {
	var opts []config.Option

	if d.Clock != nil {
		opts = append(opts, config.WithClock(d.Clock))
	}

	if d.Region != "" {
		opts = append(opts, config.WithRegion(d.Region))
	}

	if d.Realm != "" {
		opts = append(opts, config.WithRealm(d.Realm))
	}

	if d.TenancyOCID != "" {
		opts = append(opts, config.WithTenancyOCID(d.TenancyOCID))
	}

	if d.CompartmentID != "" {
		opts = append(opts, config.WithCompartmentID(d.CompartmentID))
	}

	return opts
}
