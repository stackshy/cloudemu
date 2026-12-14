package transfer

import (
	"context"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/transfer/driver"
)

const (
	maxExternalIDLen = 256
	maxHomeDirLen    = 1024
	maxPolicyLen     = 2048
	minRoleLen       = 20
	maxRoleLen       = 2048
	maxMappings      = 50000
)

var (
	externalIDRe = regexp.MustCompile(`^S-1-[\d-]+$`)
	roleRe       = regexp.MustCompile(`^arn:.*role/\S+$`)
)

// accessKey builds the composite key for an access within a server.
func accessKey(serverID, externalID string) string { return serverID + userKeySep + externalID }

// CreateAccess creates an access on a server.
//
//nolint:gocritic // hugeParam: taken by value to match the driver interface / copy semantics
func (m *Mock) CreateAccess(_ context.Context, in driver.Access) error {
	if err := validateNewAccess(&in); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.servers.Get(in.ServerID); !ok {
		return notFound("server %s does not exist", in.ServerID)
	}

	key := accessKey(in.ServerID, in.ExternalID)
	if _, ok := m.accesses.Get(key); ok {
		return alreadyExists("access %s already exists on server %s", in.ExternalID, in.ServerID)
	}

	if in.HomeDirectoryType == "" {
		in.HomeDirectoryType = driver.HomeDirectoryPath
	}

	m.accesses.Set(key, copyAccess(in))

	return nil
}

// validateNewAccess checks every CreateAccess input rule.
func validateNewAccess(in *driver.Access) error {
	if err := validateExternalID(in.ExternalID); err != nil {
		return err
	}

	if !roleValid(in.Role) {
		return invalidRequest("Role must be an IAM role ARN")
	}

	if err := validateAccessFields(in.HomeDirectory, in.HomeDirectoryType, in.Policy, in.HomeDirectoryMappings); err != nil {
		return err
	}

	if in.HomeDirectoryType == driver.HomeDirectoryLogical && len(in.HomeDirectoryMappings) == 0 {
		return invalidRequest("HomeDirectoryMappings are required when HomeDirectoryType is LOGICAL")
	}

	if in.HomeDirectoryType != driver.HomeDirectoryLogical && len(in.HomeDirectoryMappings) > 0 {
		return invalidRequest("HomeDirectoryMappings can be set only when HomeDirectoryType is LOGICAL")
	}

	return nil
}

// DescribeAccess returns a deep copy of an access.
func (m *Mock) DescribeAccess(_ context.Context, serverID, externalID string) (*driver.Access, error) {
	if _, ok := m.servers.Get(serverID); !ok {
		return nil, notFound("server %s does not exist", serverID)
	}

	a, ok := m.accesses.Get(accessKey(serverID, externalID))
	if !ok {
		return nil, notFound("access %s does not exist on server %s", externalID, serverID)
	}

	out := copyAccess(a)

	return &out, nil
}

// UpdateAccess applies the mutable-field delta to an access.
func (m *Mock) UpdateAccess(_ context.Context, serverID, externalID string, upd driver.AccessUpdate) error {
	if upd.Role != nil && !roleValid(*upd.Role) {
		return invalidRequest("Role must be an IAM role ARN")
	}

	if err := validateAccessUpdate(&upd); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.servers.Get(serverID); !ok {
		return notFound("server %s does not exist", serverID)
	}

	key := accessKey(serverID, externalID)

	a, ok := m.accesses.Get(key)
	if !ok {
		return notFound("access %s does not exist on server %s", externalID, serverID)
	}

	a = copyAccess(a)

	if err := applyAccessUpdate(&a, &upd); err != nil {
		return err
	}

	m.accesses.Set(key, a)

	return nil
}

func validateAccessUpdate(upd *driver.AccessUpdate) error {
	var homeDir, homeType, policy string

	if upd.HomeDirectory != nil {
		homeDir = *upd.HomeDirectory
	}

	if upd.HomeDirectoryType != nil {
		homeType = *upd.HomeDirectoryType
	}

	if upd.Policy != nil {
		policy = *upd.Policy
	}

	return validateAccessFields(homeDir, homeType, policy, upd.HomeDirectoryMappings)
}

// applyAccessUpdate merges the delta into a and checks the resulting
// HomeDirectoryType/HomeDirectoryMappings combination.
func applyAccessUpdate(a *driver.Access, upd *driver.AccessUpdate) error {
	if upd.Role != nil {
		a.Role = *upd.Role
	}

	if upd.HomeDirectory != nil {
		a.HomeDirectory = *upd.HomeDirectory
	}

	if upd.Policy != nil {
		a.Policy = *upd.Policy
	}

	if upd.PosixProfile != nil {
		a.PosixProfile = copyPosixProfile(upd.PosixProfile)
	}

	return applyAccessHomeDir(a, upd)
}

func applyAccessHomeDir(a *driver.Access, upd *driver.AccessUpdate) error {
	if upd.HomeDirectoryType != nil {
		a.HomeDirectoryType = *upd.HomeDirectoryType
		if a.HomeDirectoryType == "" {
			a.HomeDirectoryType = driver.HomeDirectoryPath
		}

		if a.HomeDirectoryType == driver.HomeDirectoryPath && upd.HomeDirectoryMappings == nil {
			a.HomeDirectoryMappings = nil
		}
	}

	if upd.HomeDirectoryMappings != nil {
		if a.HomeDirectoryType != driver.HomeDirectoryLogical {
			return invalidRequest("HomeDirectoryMappings can be set only when HomeDirectoryType is LOGICAL")
		}

		a.HomeDirectoryMappings = copyHomeDirMappings(upd.HomeDirectoryMappings)
	}

	if a.HomeDirectoryType == driver.HomeDirectoryLogical && len(a.HomeDirectoryMappings) == 0 {
		return invalidRequest("HomeDirectoryMappings are required when HomeDirectoryType is LOGICAL")
	}

	return nil
}

// DeleteAccess removes an access from a server.
func (m *Mock) DeleteAccess(_ context.Context, serverID, externalID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.servers.Get(serverID); !ok {
		return notFound("server %s does not exist", serverID)
	}

	key := accessKey(serverID, externalID)
	if _, ok := m.accesses.Get(key); !ok {
		return notFound("access %s does not exist on server %s", externalID, serverID)
	}

	m.accesses.Delete(key)

	return nil
}

// ListAccesses returns access summaries for a server sorted by ExternalID.
func (m *Mock) ListAccesses(_ context.Context, serverID string, page driver.Pagination) ([]driver.ListedAccess, string, error) {
	if _, ok := m.servers.Get(serverID); !ok {
		return nil, "", notFound("server %s does not exist", serverID)
	}

	keys := sortedKeys(m.accessKeysForServer(serverID))
	all := make([]driver.ListedAccess, 0, len(keys))

	for _, key := range keys {
		a, ok := m.accesses.Get(key)
		if !ok {
			continue
		}

		all = append(all, driver.ListedAccess{
			ExternalID:        a.ExternalID,
			HomeDirectory:     a.HomeDirectory,
			HomeDirectoryType: a.HomeDirectoryType,
			Role:              a.Role,
		})
	}

	return paginate(all, page)
}

func validateExternalID(id string) error {
	if id == "" || len(id) > maxExternalIDLen || !externalIDRe.MatchString(id) {
		return invalidRequest("ExternalId must match S-1-[\\d-]+ and be 1-%d characters", maxExternalIDLen)
	}

	return nil
}

func roleValid(role string) bool {
	return len(role) >= minRoleLen && len(role) <= maxRoleLen && roleRe.MatchString(role)
}

// validateAccessFields checks the optional fields shared by create and update.
func validateAccessFields(homeDir, homeType, policy string, mappings []driver.HomeDirectoryMapEntry) error {
	if len(homeDir) > maxHomeDirLen || (homeDir != "" && !strings.HasPrefix(homeDir, "/")) {
		return invalidRequest("HomeDirectory must be empty or start with '/' and be at most %d characters", maxHomeDirLen)
	}

	if homeType != "" && homeType != driver.HomeDirectoryPath && homeType != driver.HomeDirectoryLogical {
		return invalidRequest("invalid HomeDirectoryType %q", homeType)
	}

	if len(policy) > maxPolicyLen {
		return invalidRequest("Policy must be at most %d characters", maxPolicyLen)
	}

	return validateMappings(mappings)
}

func validateMappings(mappings []driver.HomeDirectoryMapEntry) error {
	if mappings != nil && (len(mappings) == 0 || len(mappings) > maxMappings) {
		return invalidRequest("HomeDirectoryMappings must contain 1-%d entries", maxMappings)
	}

	for _, e := range mappings {
		if e.Entry == "" || e.Target == "" {
			return invalidRequest("each HomeDirectoryMappings item requires Entry and Target")
		}
	}

	return nil
}
