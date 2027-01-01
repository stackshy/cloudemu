package postgresflex

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

var (
	_ rdsdriver.VirtualEndpoints  = (*Mock)(nil)
	_ rdsdriver.ServerNameChecker = (*Mock)(nil)
)

const (
	endpointReadWrite = "ReadWrite"
	serverDomain      = ".postgres.database.azure.com"

	minNameLength = 3
	maxNameLength = 63

	invalidNameMessage = "Server name must have 3 to 63 lower-case letters, digits or hyphens, " +
		"and can't start or end with a hyphen."
)

func cloneEndpoint(e *rdsdriver.VirtualEndpoint) *rdsdriver.VirtualEndpoint {
	out := *e
	out.Members = slices.Clone(e.Members)
	out.Hosts = slices.Clone(e.Hosts)

	return &out
}

func endpointKey(server, name string) string { return childKey(server, strings.ToLower(name)) }

// SetVirtualEndpoint creates a virtual endpoint on a primary server, or
// replaces the one with the same name. A server has at most one, and its name
// is a DNS name, so it is unique across servers.
//
//cloudemu:operation arm
func (m *Mock) SetVirtualEndpoint(
	_ context.Context, cfg rdsdriver.VirtualEndpointConfig,
) (*rdsdriver.VirtualEndpoint, error) {
	valid, _ := regexp.MatchString(`^[A-Za-z0-9][A-Za-z0-9-]*[A-Za-z0-9]$`, cfg.Name)
	if !valid || len(cfg.Name) < minNameLength || len(cfg.Name) > maxNameLength {
		return nil, invalidEndpoint("virtual endpoint name %q is invalid: it must have 3 to 63 letters, digits or "+
			"hyphens, and start and end with a letter or digit", cfg.Name)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.requireServer(cfg.Server); err != nil {
		return nil, err
	}

	if inst, _ := m.instances.Get(cfg.Server); inst.ReadReplicaSource != "" {
		return nil, invalidEndpoint("server %q is a read replica: virtual endpoints belong to the primary server", cfg.Server)
	}

	if err := m.endpointTakenLocked(&cfg); err != nil {
		return nil, err
	}

	return m.storeEndpointLocked(&cfg)
}

// endpointTakenLocked returns an error when the server already has another
// virtual endpoint, or another server uses the name. The caller holds the lock.
func (m *Mock) endpointTakenLocked(cfg *rdsdriver.VirtualEndpointConfig) error {
	for _, e := range m.virtualEndpoints.SortedValues() {
		same := strings.EqualFold(e.Name, cfg.Name)

		switch {
		case e.Server == cfg.Server && !same:
			return cerrors.Newf(cerrors.AlreadyExists, "server %q already has the virtual endpoint %q", cfg.Server, e.Name)
		case e.Server != cfg.Server && same:
			return cerrors.Newf(cerrors.AlreadyExists, "virtual endpoint name %q is already in use", cfg.Name)
		}
	}

	return nil
}

// UpdateVirtualEndpoint changes the endpoint type or the read-only target of an
// existing virtual endpoint. Fields left empty keep their value.
//
//cloudemu:operation arm
func (m *Mock) UpdateVirtualEndpoint(
	_ context.Context, cfg rdsdriver.VirtualEndpointConfig,
) (*rdsdriver.VirtualEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, ok := m.virtualEndpoints.Get(endpointKey(cfg.Server, cfg.Name))
	if !ok {
		return nil, endpointNotFound(cfg.Server, cfg.Name)
	}

	cfg.Name = cur.Name

	if cfg.EndpointType == "" {
		cfg.EndpointType = cur.EndpointType
	}

	if cfg.Members == nil {
		cfg.Members = cur.Members
	}

	return m.storeEndpointLocked(&cfg)
}

// storeEndpointLocked validates and stores cfg. Azure reports the primary as
// the first member, whether or not the request names it. The caller holds the
// write lock.
func (m *Mock) storeEndpointLocked(cfg *rdsdriver.VirtualEndpointConfig) (*rdsdriver.VirtualEndpoint, error) {
	if !strings.EqualFold(cfg.EndpointType, endpointReadWrite) {
		return nil, invalidEndpoint("endpointType %q is invalid: it must be %s", cfg.EndpointType, endpointReadWrite)
	}

	members := []string{cfg.Server}

	for _, name := range cfg.Members {
		if name == cfg.Server {
			continue
		}

		if member, ok := m.instances.Get(name); !ok || member.ReadReplicaSource != cfg.Server {
			return nil, invalidEndpoint("member %q is not server %q or one of its read replicas", name, cfg.Server)
		}

		members = append(members, name)
	}

	if len(members) > 2 { //nolint:mnd // the primary and one read target
		return nil, invalidEndpoint("a virtual endpoint can point to one read target, got %d", len(members)-1)
	}

	e := rdsdriver.VirtualEndpoint{
		Server: cfg.Server, Name: cfg.Name, EndpointType: endpointReadWrite, Members: members,
		Hosts: []string{cfg.Name + ".reader" + serverDomain, cfg.Name + ".writer" + serverDomain},
		ARN:   m.childARN(cfg.Server, "virtualEndpoints", cfg.Name),
	}

	m.virtualEndpoints.Set(endpointKey(cfg.Server, cfg.Name), e)

	return cloneEndpoint(&e), nil
}

func invalidRequest(format string, args ...any) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, fmt.Sprintf(format, args...))
}

func invalidEndpoint(format string, args ...any) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, fmt.Sprintf(format, args...))
}

func endpointNotFound(server, name string) error {
	return cerrors.Newf(cerrors.NotFound, "virtual endpoint %q not found on server %q", name, server)
}

// dropMemberLocked points the read-only listener of every endpoint that used a
// deleted server back to its primary. The caller holds the write lock.
func (m *Mock) dropMemberLocked(server string) {
	for _, key := range m.virtualEndpoints.Keys() {
		e, ok := m.virtualEndpoints.Get(key)
		if !ok || !slices.Contains(e.Members, server) {
			continue
		}

		e.Members = slices.DeleteFunc(slices.Clone(e.Members), func(name string) bool { return name == server })
		m.virtualEndpoints.Set(key, e)
	}
}

// GetVirtualEndpoint returns one virtual endpoint.
func (m *Mock) GetVirtualEndpoint(_ context.Context, server, name string) (*rdsdriver.VirtualEndpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	e, ok := m.virtualEndpoints.Get(endpointKey(server, name))
	if !ok {
		return nil, endpointNotFound(server, name)
	}

	return cloneEndpoint(&e), nil
}

// ListVirtualEndpoints returns the virtual endpoints of a server.
func (m *Mock) ListVirtualEndpoints(_ context.Context, server string) ([]rdsdriver.VirtualEndpoint, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := m.requireServer(server); err != nil {
		return nil, err
	}

	out := []rdsdriver.VirtualEndpoint{}

	for _, e := range m.virtualEndpoints.SortedValues() {
		if e.Server == server {
			out = append(out, *cloneEndpoint(&e))
		}
	}

	return out, nil
}

// DeleteVirtualEndpoint removes one virtual endpoint.
//
//cloudemu:operation arm
func (m *Mock) DeleteVirtualEndpoint(_ context.Context, server, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.virtualEndpoints.Delete(endpointKey(server, name)) {
		return endpointNotFound(server, name)
	}

	return nil
}

func validServerName(name string) bool {
	ok, _ := regexp.MatchString(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`, name)

	return ok && len(name) >= minNameLength && len(name) <= maxNameLength
}

// CheckServerName reports whether a new flexible server can take name.
func (m *Mock) CheckServerName(
	_ context.Context, name, resourceType string,
) (*rdsdriver.NameAvailability, error) {
	if !strings.EqualFold(resourceType, armProvider+"/"+armResourceType) {
		return nil, invalidRequest("type must be %s/%s", armProvider, armResourceType)
	}

	if !validServerName(name) {
		return &rdsdriver.NameAvailability{Name: name, Reason: "Invalid", Message: invalidNameMessage}, nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if _, ok := m.instances.Get(name); ok {
		return &rdsdriver.NameAvailability{Name: name, Reason: "AlreadyExists",
			Message: "Specified server name is already used."}, nil
	}

	return &rdsdriver.NameAvailability{Name: name, Available: true}, nil
}
