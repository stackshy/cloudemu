package scope

import (
	"context"
	"net"
	"strings"
)

// The kinds routes declare.
const (
	DataPlaneCognitive        = "cognitive"
	DataPlaneCosmos           = "cosmos"
	DataPlaneDatabricks       = "databricks"
	DataPlaneEventGrid        = "eventgrid"
	DataPlaneKeyVault         = "keyvault"
	DataPlaneKusto            = "kusto"
	DataPlaneNotificationHubs = "notificationhubs"
	DataPlaneSearch           = "search"
	DataPlaneServiceBus       = "servicebus"
	DataPlaneStorage          = "storage"
)

// DataPlaneKind says how the requests of one data plane name the resource they
// belong to: the Databricks workspace, the Kusto cluster, the storage account.
type DataPlaneKind struct {
	// Service is the name routes declare the kind by, such as DataPlaneDatabricks.
	Service string
	// HostSuffix holds the DNS suffixes of the service's endpoints.
	HostSuffix []string
	// KeepCase hands Parse the host as the client wrote it, for a provider that
	// looks its parents up by the exact name they were created with.
	KeepCase bool
	// Header is the request header that names the parent when the host does
	// not. Empty for a service without one.
	Header string
	// Parse returns the key of the parent. host is lower case unless
	// KeepCase is set, without a port, and empty unless it ends in one of HostSuffix. It reads no state, so a
	// key may name a parent that does not exist.
	Parse func(host, header string) (key string, ok bool)
}

// DataPlaneParent is the resource a data-plane call belongs to.
type DataPlaneParent struct {
	Service string
	// Key is what the host or the header named.
	Key string
	// Default is set when neither named a parent, as for a client pointed at
	// 127.0.0.1. The call then uses the implicit default parent.
	Default bool
	// ID is the id the provider keeps the parent's data under. It is empty
	// until the parent was looked up.
	ID string
}

// Parent returns the parent a request names. host is its Host and header the
// value of its k.Header.
func (k *DataPlaneKind) Parent(host, header string) DataPlaneParent {
	key, ok := k.Parse(k.serviceHost(host), strings.TrimSpace(header))
	if !ok {
		return DataPlaneParent{Service: k.Service, Default: true}
	}

	return DataPlaneParent{Service: k.Service, Key: key}
}

// serviceHost returns host without its port, in lower case unless KeepCase is
// set, or "" when it is not an endpoint of the service.
func (k *DataPlaneKind) serviceHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	lower := strings.ToLower(host)
	if !k.KeepCase {
		host = lower
	}

	for _, suffix := range k.HostSuffix {
		if len(lower) > len(suffix) && strings.HasSuffix(lower, suffix) {
			return host
		}
	}

	return ""
}

// WithDataPlane returns a copy of ctx whose Request carries parent and keeps
// every other field.
func WithDataPlane(ctx context.Context, parent DataPlaneParent) context.Context {
	req, _ := FromContext(ctx)
	req.DataPlane = parent

	return WithRequest(ctx, req)
}

// DataPlaneID returns the id of the data-plane parent on ctx. It is empty,
// which providers take as their default parent, when none was stamped.
func DataPlaneID(ctx context.Context) string {
	req, _ := FromContext(ctx)

	return req.DataPlane.ID
}
