package servicenetworking

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

// Keep the project prefix for purge and sort by network, then service.
func connectionKey(network, service string) string {
	return network + "\x00" + service
}

// Connect returns an existing connection unchanged or creates one.
//
//cloudemu:operation lro
func (m *Mock) Connect(_ context.Context, cfg driver.ConnectionConfig) (*driver.Connection, error) {
	if cfg.Service == "" || cfg.Service == driver.AllServices {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid parent %q: name one service", cfg.Service)
	}

	network, err := validateConnection(cfg)
	if err != nil {
		return nil, err
	}

	c := driver.Connection{
		Network:               network,
		Peering:               driver.PeeringName,
		Service:               "services/" + cfg.Service,
		ReservedPeeringRanges: slices.Clone(cfg.ReservedPeeringRanges),
	}
	key := connectionKey(c.Network, c.Service)

	for !m.connections.SetIfAbsent(key, c) {
		existing, ok := m.connections.Get(key)
		if !ok {
			continue // A concurrent delete won. Retry the insert.
		}

		if len(cfg.ReservedPeeringRanges) != 0 && !sameRanges(existing.ReservedPeeringRanges, cfg.ReservedPeeringRanges) {
			return nil, cerrors.Newf(cerrors.FailedPrecondition,
				"Cannot modify allocated ranges in CreateConnection. Please use UpdateConnection. Existing allocated IP ranges: %s.",
				strings.Join(existing.ReservedPeeringRanges, ", "))
		}

		c = existing

		break
	}

	out := c.Clone()

	return &out, nil
}

// UpdateConnection changes only the selected ranges of an existing connection.
//
//cloudemu:operation lro
func (m *Mock) UpdateConnection(_ context.Context, cfg driver.ConnectionConfig) (*driver.Connection, error) {
	network, err := validateConnection(cfg)
	if err != nil {
		return nil, err
	}

	opts := cmp.Or(cfg.Update, &driver.UpdateOptions{})

	setRanges, err := maskCoversRanges(opts.UpdateMask)
	if err != nil {
		return nil, err
	}

	key := connectionKey(network, "services/"+cfg.Service)

	if !matchesPeering(opts.Peering) {
		return nil, missingConnection(cfg.Service, opts.Peering, network)
	}

	if !setRanges {
		c, ok := m.connections.Get(key)
		if !ok {
			return nil, missingConnection(cfg.Service, opts.Peering, network)
		}

		out := c.Clone()

		return &out, nil
	}

	var out driver.Connection

	found, err := m.connections.Mutate(key, func(c *driver.Connection) error {
		if updateErr := updateRanges(c, cfg.ReservedPeeringRanges, opts.Force); updateErr != nil {
			return updateErr
		}

		out = c.Clone()

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, missingConnection(cfg.Service, opts.Peering, network)
	}

	return &out, nil
}

func updateRanges(c *driver.Connection, ranges []string, force bool) error {
	if !force {
		removed := slices.DeleteFunc(c.ReservedPeeringRanges, func(r string) bool {
			return slices.Contains(ranges, r)
		})
		if len(removed) != 0 {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"Cannot remove allocated ranges %s from the connection unless force is set to true.", strings.Join(removed, ", "))
		}
	}

	c.ReservedPeeringRanges = slices.Clone(ranges)

	return nil
}

// DeleteConnection preserves the network-only call when the service is unambiguous.
//
//cloudemu:operation lro
func (m *Mock) DeleteConnection(_ context.Context, network string) error {
	network, err := networkName(network)
	if err != nil {
		return err
	}

	found := false
	_, err = m.connections.DeleteWhere(func(_ string, c driver.Connection) (bool, error) {
		if c.Network != network {
			return false, nil
		}

		if found {
			return false, cerrors.New(cerrors.InvalidArgument, "multiple connections on the network: name one service")
		}

		found = true

		return true, nil
	})

	return err
}

// DeleteServiceConnection removes only the specified service's connection.
//
//cloudemu:operation lro
//cloudemu:name DeleteConnection
func (m *Mock) DeleteServiceConnection(_ context.Context, service, peering, network string) error {
	network, err := networkName(network)
	if err != nil {
		return err
	}

	if !matchesPeering(peering) || !m.connections.Delete(connectionKey(network, "services/"+service)) {
		return missingConnection(service, peering, network)
	}

	return nil
}

func matchesPeering(peering string) bool {
	return peering == "" || peering == "-" || peering == driver.PeeringName
}

func missingConnection(service, peering, network string) error {
	return cerrors.Newf(cerrors.NotFound,
		"connection services/%s/connections/%s not found for network %s", service, peering, network)
}

// ListConnections returns the connections of every service.
func (m *Mock) ListConnections(ctx context.Context, network string) ([]driver.Connection, error) {
	return m.ListServiceConnections(ctx, driver.AllServices, network)
}

// ListServiceConnections returns independent copies in network and service order.
//
//cloudemu:name ListConnections
func (m *Mock) ListServiceConnections(_ context.Context, service, network string) ([]driver.Connection, error) {
	if network != driver.AllNetworks && network != "" {
		var err error

		network, err = networkName(network)
		if err != nil {
			return nil, err
		}
	}

	out := []driver.Connection{}

	for _, c := range m.connections.SortedValues() {
		if (service == driver.AllServices || c.Service == "services/"+service) &&
			(network == "" || network == driver.AllNetworks || network == c.Network) {
			out = append(out, c.Clone())
		}
	}

	return out, nil
}

// Compute self links and short names identify the same consumer network.
var networkPattern = regexp.MustCompile(
	`^(?:https?://(?:www|compute)\.googleapis\.com/compute/(?:v1|beta|alpha)/|//compute\.googleapis\.com/)?` +
		`(projects/[a-zA-Z0-9][a-zA-Z0-9.:-]*/global/networks/[a-zA-Z0-9][a-zA-Z0-9-]*)$`)

func networkName(network string) (string, error) {
	match := networkPattern.FindStringSubmatch(network)
	if match == nil {
		return "", cerrors.New(cerrors.InvalidArgument,
			"network is required, in the format projects/{project}/global/networks/{network}")
	}

	return match[1], nil
}

func validateConnection(cfg driver.ConnectionConfig) (string, error) {
	network, err := networkName(cfg.Network)
	if err != nil {
		return "", err
	}

	if slices.Contains(cfg.ReservedPeeringRanges, "") {
		return "", cerrors.New(cerrors.InvalidArgument, "reservedPeeringRanges must not contain an empty range name")
	}

	return network, nil
}

// Update-mask paths accepted for fields other than reservedPeeringRanges.
const (
	maskNetwork = "network"
	maskService = "service"
	maskPeering = "peering"
)

// maskCoversRanges reports whether an update mask selects the ranges, the only
// field an update changes. The other fields of a connection are valid in a
// mask and have no effect: network addresses the connection, and service and
// peering are output only.
func maskCoversRanges(mask []string) (bool, error) {
	covers := len(mask) == 0

	for _, path := range mask {
		switch path {
		case "*", "reservedPeeringRanges", "reserved_peering_ranges":
			covers = true
		case maskNetwork, maskService, maskPeering:
		default:
			return false, cerrors.Newf(cerrors.InvalidArgument, "invalid field %q in updateMask", path)
		}
	}

	return covers, nil
}

// sameRanges compares two range lists without regard to order.
func sameRanges(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
