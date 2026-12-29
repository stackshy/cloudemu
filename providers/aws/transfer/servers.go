package transfer

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

// maxProtocols is Transfer's cap on the Protocols array (SFTP/FTP/FTPS/AS2).
const maxProtocols = 4

// CreateServer creates a server, materializing the real Transfer defaults and
// returning its generated ServerID.
//
//nolint:gocritic // hugeParam: taken by value to match the driver interface / copy semantics
func (m *Mock) CreateServer(_ context.Context, in driver.Server) (string, error) {
	if err := validateServerInput(&in); err != nil {
		return "", err
	}

	applyServerDefaults(&in)

	if err := validateProtocolRules(&in); err != nil {
		return "", err
	}

	if err := m.checkWorkflowDetails(in.WorkflowDetails); err != nil {
		return "", err
	}

	id := newServerID()
	in.ServerID = id
	in.Arn = m.serverARN(id)
	in.HostKeyFingerprint = hostKeyFingerprint(id)
	in.State = driver.StateOnline
	in.UserCount = 0

	m.mu.Lock()
	defer m.mu.Unlock()

	m.servers.Set(id, copyServer(in))

	if len(in.Tags) > 0 {
		m.storeTags(in.Arn, in.Tags)
	}

	return id, nil
}

// validateServerInput rejects invalid enum values and an over-long Protocols
// list before the server is materialized.
func validateServerInput(in *driver.Server) error {
	if in.Domain != "" && !validDomain(in.Domain) {
		return invalidRequest("invalid Domain %q", in.Domain)
	}

	if err := validateProtocols(in.Protocols); err != nil {
		return err
	}

	if in.EndpointType != "" && !validEndpointType(in.EndpointType) {
		return invalidRequest("invalid EndpointType %q", in.EndpointType)
	}

	if in.IdentityProviderType != "" && !validIdentityProviderType(in.IdentityProviderType) {
		return invalidRequest("invalid IdentityProviderType %q", in.IdentityProviderType)
	}

	return nil
}

func validDomain(d string) bool {
	return d == driver.DomainS3 || d == driver.DomainEFS
}

func validateProtocols(protocols []string) error {
	if len(protocols) > maxProtocols {
		return invalidRequest("at most %d protocols are allowed", maxProtocols)
	}

	seen := make(map[string]bool, len(protocols))

	for _, p := range protocols {
		if !validProtocol(p) {
			return invalidRequest("invalid protocol %q", p)
		}

		if seen[p] {
			return invalidRequest("duplicate protocol %q", p)
		}

		seen[p] = true
	}

	return nil
}

func validEndpointType(t string) bool {
	switch t {
	case driver.EndpointTypePublic, driver.EndpointTypeVPC, driver.EndpointTypeVPCEndpoint:
		return true
	default:
		return false
	}
}

func validIdentityProviderType(t string) bool {
	switch t {
	case driver.IdentityProviderServiceManaged, driver.IdentityProviderAPIGateway,
		driver.IdentityProviderDirectory, driver.IdentityProviderLambda:
		return true
	default:
		return false
	}
}

// validateProtocolRules enforces AWS Transfer cross-field rules on the
// effective server state (defaults applied on create, delta merged on update).
func validateProtocolRules(s *driver.Server) error {
	if err := validateAS2Rules(s); err != nil {
		return err
	}

	return validateFTPRules(s)
}

func validateAS2Rules(s *driver.Server) error {
	if !slices.Contains(s.Protocols, driver.ProtocolAS2) {
		return nil
	}

	if slices.Contains(s.Protocols, driver.ProtocolSFTP) {
		return invalidRequest("AS2 cannot be combined with SFTP")
	}

	if s.EndpointType != driver.EndpointTypeVPC {
		return invalidRequest("AS2 requires EndpointType VPC")
	}

	if s.Domain != driver.DomainS3 {
		return invalidRequest("AS2 requires Domain S3")
	}

	return nil
}

func validateFTPRules(s *driver.Server) error {
	hasFTP := slices.Contains(s.Protocols, driver.ProtocolFTP)
	hasFTPS := slices.Contains(s.Protocols, driver.ProtocolFTPS)

	if !hasFTP && !hasFTPS {
		return nil
	}

	if s.EndpointType != driver.EndpointTypeVPC {
		return invalidRequest("FTP and FTPS require EndpointType VPC")
	}

	if s.IdentityProviderType == driver.IdentityProviderServiceManaged {
		return invalidRequest("FTP and FTPS require AWS_DIRECTORY_SERVICE, AWS_LAMBDA, or API_GATEWAY IdentityProviderType")
	}

	if hasFTPS && s.Certificate == "" {
		return invalidRequest("FTPS requires a Certificate")
	}

	return nil
}

func validProtocol(p string) bool {
	switch p {
	case driver.ProtocolSFTP, driver.ProtocolFTP, driver.ProtocolFTPS, driver.ProtocolAS2:
		return true
	default:
		return false
	}
}

// applyServerDefaults fills the real Transfer defaults into an omitted field so
// DescribeServer echoes concrete values (matching what Terraform reads back).
func applyServerDefaults(in *driver.Server) {
	if in.Domain == "" {
		in.Domain = driver.DomainS3
	}

	if in.EndpointType == "" {
		in.EndpointType = driver.EndpointTypePublic
	}

	if in.IdentityProviderType == "" {
		in.IdentityProviderType = driver.IdentityProviderServiceManaged
	}

	if len(in.Protocols) == 0 {
		in.Protocols = []string{driver.ProtocolSFTP}
	}

	if in.SecurityPolicyName == "" {
		in.SecurityPolicyName = driver.DefaultSecurityPolicyName
	}
}

// DescribeServer returns a deep copy of a server.
func (m *Mock) DescribeServer(_ context.Context, serverID string) (*driver.Server, error) {
	s, ok := m.servers.Get(serverID)
	if !ok {
		return nil, notFound("server %s does not exist", serverID)
	}

	out := copyServer(s)

	return &out, nil
}

// UpdateServer applies the mutable-field delta to a server.
//
//nolint:gocritic // hugeParam: taken by value to match the driver interface / copy semantics
func (m *Mock) UpdateServer(_ context.Context, serverID string, upd driver.ServerUpdate) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, ok := m.servers.Get(serverID)
	if !ok {
		return notFound("server %s does not exist", serverID)
	}

	if err := validateServerUpdateFields(&upd); err != nil {
		return err
	}

	merged := copyServer(s)
	applyServerUpdate(&merged, &upd)

	if updatesProtocolRuleFields(&upd) {
		if err := validateProtocolRules(&merged); err != nil {
			return err
		}
	}

	if err := m.checkWorkflowDetails(upd.WorkflowDetails); err != nil {
		return err
	}

	m.servers.Set(serverID, merged)

	return nil
}

func validateServerUpdateFields(upd *driver.ServerUpdate) error {
	if err := validateProtocols(upd.Protocols); err != nil {
		return err
	}

	if upd.EndpointType != nil && !validEndpointType(*upd.EndpointType) {
		return invalidRequest("invalid EndpointType %q", *upd.EndpointType)
	}

	if upd.IdentityProviderType != nil && !validIdentityProviderType(*upd.IdentityProviderType) {
		return invalidRequest("invalid IdentityProviderType %q", *upd.IdentityProviderType)
	}

	return nil
}

func updatesProtocolRuleFields(upd *driver.ServerUpdate) bool {
	return upd.EndpointType != nil ||
		upd.Protocols != nil ||
		upd.Certificate != nil ||
		upd.IdentityProviderType != nil
}

// applyServerUpdate mutates s in place from the supplied delta.
func applyServerUpdate(s *driver.Server, upd *driver.ServerUpdate) {
	assignString(&s.EndpointType, upd.EndpointType)
	assignString(&s.IdentityProviderType, upd.IdentityProviderType)
	assignString(&s.LoggingRole, upd.LoggingRole)
	assignString(&s.SecurityPolicyName, upd.SecurityPolicyName)
	assignString(&s.Certificate, upd.Certificate)
	assignString(&s.PreAuthenticationLoginBanner, upd.PreAuthenticationLoginBanner)
	assignString(&s.PostAuthenticationLoginBanner, upd.PostAuthenticationLoginBanner)

	if upd.EndpointDetails != nil {
		s.EndpointDetails = copyEndpointDetails(upd.EndpointDetails)
	}

	if upd.IdentityProviderDetails != nil {
		s.IdentityProviderDetails = copyStringMap(upd.IdentityProviderDetails)
	}

	if upd.Protocols != nil {
		s.Protocols = copyStringSlice(upd.Protocols)
	}

	if upd.WorkflowDetails != nil {
		s.WorkflowDetails = copyWorkflowDetails(upd.WorkflowDetails)
	}
}

func assignString(dst, src *string) {
	if src != nil {
		*dst = *src
	}
}

// DeleteServer removes a server and every user hosted on it.
func (m *Mock) DeleteServer(_ context.Context, serverID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.servers.Get(serverID); !ok {
		return notFound("server %s does not exist", serverID)
	}

	for _, key := range m.userKeysForServer(serverID) {
		if u, ok := m.users.Get(key); ok {
			m.deleteTags(u.Arn)
		}

		m.users.Delete(key)
	}

	for _, key := range m.accessKeysForServer(serverID) {
		m.accesses.Delete(key)
	}

	m.servers.Delete(serverID)
	m.deleteTags(m.serverARN(serverID))

	return nil
}

// ListServers returns server summaries sorted by ServerID.
func (m *Mock) ListServers(_ context.Context, page driver.Pagination) ([]driver.ListedServer, string, error) {
	keys := sortedKeys(m.servers.Keys())
	all := make([]driver.ListedServer, 0, len(keys))

	for _, id := range keys {
		s, ok := m.servers.Get(id)
		if !ok {
			continue
		}

		all = append(all, driver.ListedServer{
			Arn:                  s.Arn,
			Domain:               s.Domain,
			IdentityProviderType: s.IdentityProviderType,
			EndpointType:         s.EndpointType,
			LoggingRole:          s.LoggingRole,
			ServerID:             s.ServerID,
			State:                s.State,
			UserCount:            s.UserCount,
		})
	}

	return paginate(all, page)
}

// StartServer transitions a server to State ONLINE.
func (m *Mock) StartServer(_ context.Context, serverID string) error {
	return m.setServerState(serverID, driver.StateOnline)
}

// StopServer transitions a server to State OFFLINE.
func (m *Mock) StopServer(_ context.Context, serverID string) error {
	return m.setServerState(serverID, driver.StateOffline)
}

func (m *Mock) setServerState(serverID, state string) error {
	if !m.servers.Update(serverID, func(s driver.Server) driver.Server {
		s = copyServer(s)
		s.State = state

		return s
	}) {
		return notFound("server %s does not exist", serverID)
	}

	return nil
}

// userKeysForServer returns the users store keys hosted on a server. Callers
// hold m.mu.
func (m *Mock) userKeysForServer(serverID string) []string {
	return keysWithPrefix(m.users.Keys(), serverID+userKeySep)
}

// accessKeysForServer returns the accesses store keys hosted on a server.
func (m *Mock) accessKeysForServer(serverID string) []string {
	return keysWithPrefix(m.accesses.Keys(), serverID+userKeySep)
}

func keysWithPrefix(keys []string, prefix string) []string {
	var out []string

	for _, key := range keys {
		if len(key) > len(prefix) && key[:len(prefix)] == prefix {
			out = append(out, key)
		}
	}

	return out
}
