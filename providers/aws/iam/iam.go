// Package iam provides an in-memory mock implementation of AWS IAM.
package iam

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const timeFormat = "2006-01-02T15:04:05Z"

// defaultMaxSessionDuration is the AWS default (1 hour) for a role's session
// duration when the create request does not specify one.
const defaultMaxSessionDuration = 3600

// The longest names AWS accepts.
const (
	maxUserNameLen  = 64
	maxRoleNameLen  = 64
	maxGroupNameLen = 128
)

// namePattern holds the characters AWS allows in user, group and role names.
var namePattern = regexp.MustCompile(`^[\w+=,.@-]+$`)

// The driver interfaces Mock implements.
var (
	_ driver.IAM                      = (*Mock)(nil)
	_ driver.AccessKeyUpdater         = (*Mock)(nil)
	_ driver.AccountSummarizer        = (*Mock)(nil)
	_ driver.AccountPasswordPolicies  = (*Mock)(nil)
	_ driver.RoleTagger               = (*Mock)(nil)
	_ driver.RoleUpdater              = (*Mock)(nil)
	_ driver.ServiceLinkedRoleCreator = (*Mock)(nil)
	_ driver.UserTagger               = (*Mock)(nil)
	_ driver.GroupMemberLister        = (*Mock)(nil)
	_ driver.RolePolicies             = (*Mock)(nil)
	_ driver.UserPolicies             = (*Mock)(nil)
	_ driver.GroupPolicies            = (*Mock)(nil)
	_ driver.PolicyEntityLister       = (*Mock)(nil)
	_ driver.PolicyAttachmentCounter  = (*Mock)(nil)
	_ driver.PermissionsBoundaries    = (*Mock)(nil)
	_ driver.PolicySimulator          = (*Mock)(nil)
	_ driver.MFADevices               = (*Mock)(nil)
	_ driver.AssumeRoleTrust          = (*Mock)(nil)
)

// Compile-time check that Mock implements the optional access-key resolver used
// by the AWS SigV4 authentication gate.
var _ driver.AccessKeyResolver = (*Mock)(nil)

// Compile-time check that Mock implements the optional access-key importer the
// seed fixtures use to bootstrap the first IAM user.
var _ driver.AccessKeyImporter = (*Mock)(nil)

// Compile-time check that Mock implements the optional policy inspector used by
// the AWS IAM authorization gate.
var _ driver.PolicyInspector = (*Mock)(nil)

// Mock is an in-memory mock implementation of the AWS IAM service.
type Mock struct {
	users            *memstore.Store[*userData]
	roles            *memstore.Store[*roleData]
	policies         *memstore.Store[*policyData]
	groups           *memstore.Store[*groupData]
	accessKeys       *memstore.Store[*accessKeyData]
	instanceProfiles *memstore.Store[*driver.InstanceProfileInfo]
	mfaDevices       *memstore.Store[*mfaDeviceData]

	mu            sync.RWMutex
	userPolicies  map[string]map[string]bool // userName -> set of managed policy ARNs
	rolePolicies  map[string]map[string]bool // roleName -> set of managed policy ARNs
	groupPolicies map[string]map[string]bool // groupName -> set of managed policy ARNs
	groupUsers    map[string]map[string]bool // groupName -> set of userNames

	userInlinePolicies  map[string]map[string]string // userName -> policyName -> document
	groupInlinePolicies map[string]map[string]string // groupName -> policyName -> document

	passwordPolicy *driver.PasswordPolicy // nil until UpdateAccountPasswordPolicy is called

	opts *config.Options
}

type userData struct {
	Name                string
	ID                  string
	ARN                 string
	Path                string
	Tags                map[string]string
	CreatedAt           string
	permissionsBoundary string // ARN of the permissions-boundary policy, if any
}

type roleData struct {
	Name                string
	ID                  string
	ARN                 string
	Path                string
	Description         string
	AssumeRolePolicyDoc string
	// TrustPrincipalIDs maps each user or role ARN the trust policy names to
	// the unique id it resolved to when the policy was saved.
	TrustPrincipalIDs   map[string]string
	MaxSessionDuration  int
	CreatedAt           string
	Tags                map[string]string
	inlinePolicies      map[string]string // policyName -> policy document JSON
	permissionsBoundary string            // ARN of the permissions-boundary policy, if any
}

type policyData struct {
	Name           string
	ID             string
	ARN            string
	Path           string
	PolicyDocument string
	Description    string
	versions       []*policyVersionData
	versionCounter int
}

type policyVersionData struct {
	VersionID      string
	PolicyDocument string
	IsDefault      bool
	CreatedAt      string
}

type groupData struct {
	Name      string
	ID        string
	ARN       string
	Path      string
	CreatedAt string
}

type accessKeyData struct {
	AccessKeyID     string
	SecretAccessKey string
	UserName        string
	Status          string
	CreatedAt       string
}

// New creates a new IAM mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		users:               memstore.New[*userData](),
		roles:               memstore.New[*roleData](),
		policies:            memstore.New[*policyData](),
		groups:              memstore.New[*groupData](),
		accessKeys:          memstore.New[*accessKeyData](),
		instanceProfiles:    memstore.New[*driver.InstanceProfileInfo](),
		mfaDevices:          memstore.New[*mfaDeviceData](),
		userPolicies:        make(map[string]map[string]bool),
		rolePolicies:        make(map[string]map[string]bool),
		groupPolicies:       make(map[string]map[string]bool),
		groupUsers:          make(map[string]map[string]bool),
		userInlinePolicies:  make(map[string]map[string]string),
		groupInlinePolicies: make(map[string]map[string]string),
		opts:                opts,
	}
}

// CreateUser creates a new IAM user.
func (m *Mock) CreateUser(_ context.Context, cfg driver.UserConfig) (*driver.UserInfo, error) {
	if cfg.Name == "" {
		return nil, errors.Newf(errors.InvalidArgument, "user name is required")
	}

	if err := checkName("userName", cfg.Name, maxUserNameLen); err != nil {
		return nil, err
	}

	if m.users.Has(cfg.Name) {
		return nil, errors.Newf(errors.AlreadyExists, "user %q already exists", cfg.Name)
	}

	path := cfg.Path
	if path == "" {
		path = "/"
	}

	id, err := uniqueID("AIDA")
	if err != nil {
		return nil, err
	}

	arn := idgen.AWSARN("iam", "", m.opts.AccountID, "user/"+strings.TrimPrefix(path, "/")+cfg.Name)
	tags := copyTags(cfg.Tags)

	u := &userData{
		Name:      cfg.Name,
		ID:        id,
		ARN:       arn,
		Path:      path,
		Tags:      tags,
		CreatedAt: m.opts.Clock.Now().UTC().Format(timeFormat),
	}
	m.users.Set(cfg.Name, u)

	info := toUserInfo(u)

	return &info, nil
}

// DeleteUser deletes the IAM user with the given name. Like real IAM it refuses
// (DeleteConflict) while managed policies are still attached, access keys still
// exist, or the user is still a member of a group. The caller must remove
// those first.
func (m *Mock) DeleteUser(_ context.Context, name string) error {
	if !m.users.Has(name) {
		return errors.Newf(errors.NotFound, "user %q not found", name)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.userPolicies[name]) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete user %q: managed policies are still attached (detach them first)", name)
	}

	if len(m.userInlinePolicies[name]) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete user %q: inline policies still exist (delete them first)", name)
	}

	for _, members := range m.groupUsers {
		if members[name] {
			return errors.Newf(errors.FailedPrecondition,
				"cannot delete user %q: still a member of a group (remove it first)", name)
		}
	}

	for _, ak := range m.accessKeys.All() {
		if ak.UserName == name {
			return errors.Newf(errors.FailedPrecondition,
				"cannot delete user %q: access keys still exist (delete them first)", name)
		}
	}

	for _, d := range m.mfaDevices.All() {
		if d.UserName == name {
			return errors.Newf(errors.FailedPrecondition,
				"cannot delete user %q: an MFA device is still enabled (deactivate it first)", name)
		}
	}

	m.users.Delete(name)
	delete(m.userPolicies, name)
	delete(m.userInlinePolicies, name)

	return nil
}

// GetUser returns the IAM user with the given name.
func (m *Mock) GetUser(_ context.Context, name string) (*driver.UserInfo, error) {
	u, ok := m.users.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "user %q not found", name)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	info := toUserInfo(u)

	return &info, nil
}

// ListUsers returns all IAM users.
func (m *Mock) ListUsers(_ context.Context) ([]driver.UserInfo, error) {
	all := m.users.All()
	result := make([]driver.UserInfo, 0, len(all))

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, u := range all {
		result = append(result, toUserInfo(u))
	}

	return result, nil
}

// CreateRole creates a new IAM role.
func (m *Mock) CreateRole(_ context.Context, cfg driver.RoleConfig) (*driver.RoleInfo, error) {
	if cfg.Name == "" {
		return nil, errors.Newf(errors.InvalidArgument, "role name is required")
	}

	if err := checkName("roleName", cfg.Name, maxRoleNameLen); err != nil {
		return nil, err
	}

	if m.roles.Has(cfg.Name) {
		return nil, errors.Newf(errors.AlreadyExists, "role %q already exists", cfg.Name)
	}

	path := cfg.Path
	if path == "" {
		path = "/"
	}

	id, err := uniqueID("AROA")
	if err != nil {
		return nil, err
	}

	arn := idgen.AWSARN("iam", "", m.opts.AccountID, "role/"+strings.TrimPrefix(path, "/")+cfg.Name)
	tags := copyTags(cfg.Tags)

	maxSession := cfg.MaxSessionDuration
	if maxSession == 0 {
		maxSession = defaultMaxSessionDuration // AWS default when unspecified
	}

	r := &roleData{
		Name:                cfg.Name,
		ID:                  id,
		ARN:                 arn,
		Path:                path,
		Description:         cfg.Description,
		AssumeRolePolicyDoc: cfg.AssumeRolePolicyDoc,
		TrustPrincipalIDs:   m.resolveTrustPrincipals(cfg.AssumeRolePolicyDoc),
		MaxSessionDuration:  maxSession,
		CreatedAt:           m.opts.Clock.Now().UTC().Format(timeFormat),
		Tags:                tags,
	}
	m.roles.Set(cfg.Name, r)

	info := toRoleInfo(r)

	return &info, nil
}

// DeleteRole deletes the IAM role with the given name. Like real IAM, it
// refuses (DeleteConflict) while managed policies are still attached or inline
// policies still exist. The caller must detach/delete them first.
func (m *Mock) DeleteRole(_ context.Context, name string) error {
	role, ok := m.roles.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "role %q not found", name)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.rolePolicies[name]) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete role %q: managed policies are still attached (detach them first)", name)
	}

	if len(role.inlinePolicies) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete role %q: inline policies still exist (delete them first)", name)
	}

	for _, p := range m.instanceProfiles.All() {
		if p.RoleName == name {
			return errors.Newf(errors.FailedPrecondition,
				"cannot delete role %q: it is still associated with instance profile %q "+
					"(remove it with RemoveRoleFromInstanceProfile first)", name, p.Name)
		}
	}

	m.roles.Delete(name)
	delete(m.rolePolicies, name)

	return nil
}

// GetRole returns the IAM role with the given name.
func (m *Mock) GetRole(_ context.Context, name string) (*driver.RoleInfo, error) {
	r, ok := m.roles.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "role %q not found", name)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	info := toRoleInfo(r)

	return &info, nil
}

// ListRoles returns all IAM roles.
func (m *Mock) ListRoles(_ context.Context) ([]driver.RoleInfo, error) {
	all := m.roles.All()
	result := make([]driver.RoleInfo, 0, len(all))

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, r := range all {
		result = append(result, toRoleInfo(r))
	}

	return result, nil
}

// CreatePolicy creates a new IAM policy.
func (m *Mock) CreatePolicy(_ context.Context, cfg driver.PolicyConfig) (*driver.PolicyInfo, error) {
	if cfg.Name == "" {
		return nil, errors.Newf(errors.InvalidArgument, "policy name is required")
	}

	path := cfg.Path
	if path == "" {
		path = "/"
	}

	id := idgen.GenerateID("ANPA")
	arn := idgen.AWSARN("iam", "", m.opts.AccountID, "policy/"+strings.TrimPrefix(path, "/")+cfg.Name)

	if m.policies.Has(arn) {
		return nil, errors.Newf(errors.AlreadyExists, "policy %q already exists", cfg.Name)
	}

	p := &policyData{
		Name:           cfg.Name,
		ID:             id,
		ARN:            arn,
		Path:           path,
		PolicyDocument: cfg.PolicyDocument,
		Description:    cfg.Description,
	}
	seedInitialVersion(p, cfg.PolicyDocument, m.opts.Clock.Now().UTC().Format(timeFormat))

	// Snapshot before publishing p to the store: once Set runs, p is shared and
	// its document may be mutated concurrently by the version operations.
	info := toPolicyInfo(p)
	m.policies.Set(arn, p)

	return &info, nil
}

// DeletePolicy deletes the IAM policy with the given ARN. Like real IAM it
// refuses (DeleteConflict) while the policy is still attached to any user or
// role, or while non-default versions still exist. The caller must detach it
// everywhere and delete non-default versions (DeletePolicyVersion) first.
func (m *Mock) DeletePolicy(_ context.Context, arn string) error {
	p, ok := m.policies.Get(arn)
	if !ok {
		return errors.Newf(errors.NotFound, "policy %q not found", arn)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.policyAttachmentCountLocked(arn) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete policy %q: still attached to one or more users or roles (detach it first)", arn)
	}

	if len(p.versions) > 1 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete policy %q: non-default versions still exist (delete them with DeletePolicyVersion first)", arn)
	}

	m.policies.Delete(arn)

	return nil
}

// policyAttachmentCountLocked returns how many users and roles currently have
// the given policy ARN attached. The caller must hold m.mu.
func (m *Mock) policyAttachmentCountLocked(arn string) int {
	count := 0

	for _, arns := range m.userPolicies {
		if arns[arn] {
			count++
		}
	}

	for _, arns := range m.rolePolicies {
		if arns[arn] {
			count++
		}
	}

	return count
}

// PolicyAttachmentCount returns how many principals have the given managed
// policy attached. It exists for the wire layer to populate AttachmentCount and
// to honor ListPolicies OnlyAttached; it is not part of the portable driver.
func (m *Mock) PolicyAttachmentCount(_ context.Context, arn string) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.policyAttachmentCountLocked(arn), nil
}

// GetPolicy returns the IAM policy with the given ARN.
func (m *Mock) GetPolicy(_ context.Context, arn string) (*driver.PolicyInfo, error) {
	// Same reasoning as attachPolicy: an AWS-managed policy is readable in
	// every real account without having been created.
	m.ensureAWSManagedPolicy(arn)

	p, ok := m.policies.Get(arn)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "policy %q not found", arn)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	info := toPolicyInfo(p)

	return &info, nil
}

// ListPolicies returns all IAM policies.
func (m *Mock) ListPolicies(_ context.Context) ([]driver.PolicyInfo, error) {
	all := m.policies.All()
	result := make([]driver.PolicyInfo, 0, len(all))

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, p := range all {
		result = append(result, toPolicyInfo(p))
	}

	return result, nil
}

const maxPolicyVersions = 5

// seedInitialVersion records the default v1 version when a policy is created.
func seedInitialVersion(p *policyData, document, createdAt string) {
	p.versionCounter = 1
	p.versions = []*policyVersionData{{
		VersionID:      "v1",
		PolicyDocument: document,
		IsDefault:      true,
		CreatedAt:      createdAt,
	}}
}

// CreatePolicyVersion adds a new version to a managed policy, optionally as the default.
func (m *Mock) CreatePolicyVersion(_ context.Context, cfg driver.PolicyVersionConfig) (*driver.PolicyVersionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.policies.Get(cfg.PolicyARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "policy %q not found", cfg.PolicyARN)
	}

	p := stored.Clone()

	if len(p.versions) >= maxPolicyVersions {
		return nil, errors.Newf(errors.ResourceExhausted,
			"policy %q already has the maximum of %d versions", cfg.PolicyARN, maxPolicyVersions)
	}

	p.versionCounter++
	v := &policyVersionData{
		VersionID:      fmt.Sprintf("v%d", p.versionCounter),
		PolicyDocument: cfg.PolicyDocument,
		IsDefault:      cfg.SetAsDefault,
		CreatedAt:      m.opts.Clock.Now().UTC().Format(timeFormat),
	}

	if cfg.SetAsDefault {
		clearDefaults(p.versions)
		p.PolicyDocument = cfg.PolicyDocument
	}

	p.versions = append(p.versions, v)

	info := toPolicyVersionInfo(v)

	m.policies.Set(cfg.PolicyARN, p)

	return &info, nil
}

// GetPolicyVersion returns a single version of a managed policy.
func (m *Mock) GetPolicyVersion(_ context.Context, policyARN, versionID string) (*driver.PolicyVersionInfo, error) {
	p, ok := m.policies.Get(policyARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "policy %q not found", policyARN)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, v := range p.versions {
		if v.VersionID == versionID {
			info := toPolicyVersionInfo(v)
			return &info, nil
		}
	}

	return nil, errors.Newf(errors.NotFound, "version %q not found for policy %q", versionID, policyARN)
}

// ListPolicyVersions returns all versions of a managed policy.
func (m *Mock) ListPolicyVersions(_ context.Context, policyARN string) ([]driver.PolicyVersionInfo, error) {
	p, ok := m.policies.Get(policyARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "policy %q not found", policyARN)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]driver.PolicyVersionInfo, 0, len(p.versions))
	for _, v := range p.versions {
		result = append(result, toPolicyVersionInfo(v))
	}

	return result, nil
}

// DeletePolicyVersion removes a non-default version of a managed policy.
func (m *Mock) DeletePolicyVersion(_ context.Context, policyARN, versionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	p, ok := m.policies.Get(policyARN)
	if !ok {
		return errors.Newf(errors.NotFound, "policy %q not found", policyARN)
	}

	for idx, v := range p.versions {
		if v.VersionID != versionID {
			continue
		}

		if v.IsDefault {
			return errors.Newf(errors.FailedPrecondition,
				"cannot delete the default version %q of policy %q", versionID, policyARN)
		}

		next := p.Clone()
		next.versions = append(next.versions[:idx], next.versions[idx+1:]...)
		m.policies.Set(policyARN, next)

		return nil
	}

	return errors.Newf(errors.NotFound, "version %q not found for policy %q", versionID, policyARN)
}

// SetDefaultPolicyVersion marks an existing version as the default for a managed policy.
func (m *Mock) SetDefaultPolicyVersion(_ context.Context, policyARN, versionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, ok := m.policies.Get(policyARN)
	if !ok {
		return errors.Newf(errors.NotFound, "policy %q not found", policyARN)
	}

	p := stored.Clone()

	target := findVersion(p.versions, versionID)
	if target == nil {
		return errors.Newf(errors.NotFound, "version %q not found for policy %q", versionID, policyARN)
	}

	clearDefaults(p.versions)

	target.IsDefault = true
	p.PolicyDocument = target.PolicyDocument

	m.policies.Set(policyARN, p)

	return nil
}

func clearDefaults(versions []*policyVersionData) {
	for _, v := range versions {
		v.IsDefault = false
	}
}

func findVersion(versions []*policyVersionData, versionID string) *policyVersionData {
	for _, v := range versions {
		if v.VersionID == versionID {
			return v
		}
	}

	return nil
}

func toPolicyVersionInfo(v *policyVersionData) driver.PolicyVersionInfo {
	return driver.PolicyVersionInfo{
		VersionID:        v.VersionID,
		PolicyDocument:   v.PolicyDocument,
		IsDefaultVersion: v.IsDefault,
		CreatedAt:        v.CreatedAt,
	}
}

func (m *Mock) attachPolicy(
	principalStore interface{ Has(string) bool },
	principalName, policyARN string,
	policyMap map[string]map[string]bool,
	entityType string,
) error {
	if !principalStore.Has(principalName) {
		return errors.Newf(errors.NotFound, "%s %q not found", entityType, principalName)
	}

	// AWS-managed policies are never created by the caller. They already
	// exist in every account, so attaching one must not require a preceding
	// CreatePolicy.
	if !m.ensureAWSManagedPolicy(policyARN) {
		return errors.Newf(errors.NotFound, "policy %q not found", policyARN)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if policyMap[principalName] == nil {
		policyMap[principalName] = make(map[string]bool)
	}

	policyMap[principalName][policyARN] = true

	return nil
}

// AttachUserPolicy attaches a policy to a user.
func (m *Mock) AttachUserPolicy(_ context.Context, userName, policyARN string) error {
	return m.attachPolicy(m.users, userName, policyARN, m.userPolicies, "user")
}

// DetachUserPolicy detaches a policy from a user.
func (m *Mock) DetachUserPolicy(_ context.Context, userName, policyARN string) error {
	if !m.users.Has(userName) {
		return errors.Newf(errors.NotFound, "user %q not found", userName)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	policies, ok := m.userPolicies[userName]
	if !ok || !policies[policyARN] {
		return errors.Newf(errors.NotFound, "policy %q is not attached to user %q", policyARN, userName)
	}

	delete(policies, policyARN)

	return nil
}

// AttachRolePolicy attaches a policy to a role.
func (m *Mock) AttachRolePolicy(_ context.Context, roleName, policyARN string) error {
	return m.attachPolicy(m.roles, roleName, policyARN, m.rolePolicies, "role")
}

// DetachRolePolicy detaches a policy from a role.
func (m *Mock) DetachRolePolicy(_ context.Context, roleName, policyARN string) error {
	if !m.roles.Has(roleName) {
		return errors.Newf(errors.NotFound, "role %q not found", roleName)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	policies, ok := m.rolePolicies[roleName]
	if !ok || !policies[policyARN] {
		return errors.Newf(errors.NotFound, "policy %q is not attached to role %q", policyARN, roleName)
	}

	delete(policies, policyARN)

	return nil
}

// ListAttachedUserPolicies returns the ARNs of policies attached to the given user.
func (m *Mock) ListAttachedUserPolicies(_ context.Context, userName string) ([]string, error) {
	if !m.users.Has(userName) {
		return nil, errors.Newf(errors.NotFound, "user %q not found", userName)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	policies := m.userPolicies[userName]
	result := make([]string, 0, len(policies))

	for arn := range policies {
		result = append(result, arn)
	}

	return result, nil
}

// ListAttachedRolePolicies returns the ARNs of policies attached to the given role.
func (m *Mock) ListAttachedRolePolicies(_ context.Context, roleName string) ([]string, error) {
	if !m.roles.Has(roleName) {
		return nil, errors.Newf(errors.NotFound, "role %q not found", roleName)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	policies := m.rolePolicies[roleName]
	result := make([]string, 0, len(policies))

	for arn := range policies {
		result = append(result, arn)
	}

	return result, nil
}

type policyDoc struct {
	Version   string        `json:"Version"`
	Statement statementList `json:"Statement"`
}

// statementList is the Statement of a policy document: a list, or a single
// statement without one.
type statementList []policyStatement

// UnmarshalJSON implements json.Unmarshaler.
func (l *statementList) UnmarshalJSON(b []byte) error {
	if !strings.HasPrefix(strings.TrimSpace(string(b)), "{") {
		return json.Unmarshal(b, (*[]policyStatement)(l))
	}

	*l = make(statementList, 1)

	return json.Unmarshal(b, &(*l)[0])
}

type policyStatement struct {
	Effect      string                    `json:"Effect"`
	Action      any                       `json:"Action"`
	NotAction   any                       `json:"NotAction"`
	Resource    any                       `json:"Resource"`
	NotResource any                       `json:"NotResource"`
	Condition   map[string]map[string]any `json:"Condition"`
}

// actionMatches reports whether the statement applies to action. Action and
// NotAction are mutually exclusive: NotAction matches every action EXCEPT those
// listed. A statement carrying neither cannot match (AWS requires one).
func (s *policyStatement) actionMatches(action string) bool {
	switch {
	case s.Action != nil:
		return matchesAction(toStringSlice(s.Action), action)
	case s.NotAction != nil:
		return !matchesAction(toStringSlice(s.NotAction), action)
	default:
		return false
	}
}

// resourceMatches reports whether the statement applies to resource. Resource
// and NotResource are mutually exclusive: NotResource matches every resource
// EXCEPT those listed. A statement carrying neither cannot match.
func (s *policyStatement) resourceMatches(resource string) bool {
	switch {
	case s.Resource != nil:
		return matchesResource(toStringSlice(s.Resource), resource)
	case s.NotResource != nil:
		return !matchesResource(toStringSlice(s.NotResource), resource)
	default:
		return false
	}
}

func toStringSlice(v any) []string {
	switch val := v.(type) {
	case string:
		return []string{val}
	case []any:
		out := make([]string, 0, len(val))

		for _, item := range val {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}

		return out
	}

	return nil
}

func matchesAction(actions []string, action string) bool {
	for _, a := range actions {
		if actionMatch(a, action) {
			return true
		}
	}

	return false
}

func matchesResource(resources []string, resource string) bool {
	for _, r := range resources {
		if globMatch(r, resource) {
			return true
		}
	}

	return false
}

func evaluatePolicy(doc, action, resource string, cctx ConditionContext) (allow, deny bool) {
	var pd policyDoc
	if err := json.Unmarshal([]byte(doc), &pd); err != nil {
		return false, false
	}

	for _, stmt := range pd.Statement {
		if !stmt.actionMatches(action) {
			continue
		}

		if !stmt.resourceMatches(resource) {
			continue
		}

		if !evaluateConditions(stmt.Condition, cctx) {
			continue
		}

		if strings.EqualFold(stmt.Effect, "Deny") {
			deny = true
		} else if strings.EqualFold(stmt.Effect, "Allow") {
			allow = true
		}
	}

	return allow, deny
}

// CheckPermission reports whether a principal (a user, role, or group friendly
// name) is allowed to perform action on resource. It evaluates the principal's
// full effective policy set: attached managed policies, inline policies, and
// (for a user) the policies inherited from every group it belongs to, and,
// when a permissions boundary is attached, intersects that set with the
// boundary: the action must be allowed by BOTH the identity policies and the
// boundary. An explicit Deny anywhere wins; the default is an implicit deny.
func (m *Mock) CheckPermission(ctx context.Context, principal, action, resource string) (bool, error) {
	return m.CheckPermissionWithContext(ctx, principal, action, resource, nil)
}

// CheckPermissionWithContext is CheckPermission with an explicit request
// condition context (aws:SourceIp, aws:CurrentTime, aws:PrincipalArn, …) so
// statements guarded by a Condition are evaluated against the real request. It
// is the AWS-only ContextualAuthorizer capability the authorization gate reaches
// via a type assertion; CheckPermission delegates here with an empty context, so
// callers that supply no keys see today's behavior.
func (m *Mock) CheckPermissionWithContext(
	_ context.Context, principal, action, resource string, cctx map[string]string,
) (bool, error) {
	req := evalRequest{action: action, resource: resource, cctx: ConditionContext(cctx)}

	return m.evaluatePrincipal(principal, req, evalKnownResource) == decisionAllowed, nil
}

// principalEntityType classifies an IAM principal named by its friendly name as
// a user, role, or group (in that precedence), or "" when no such entity exists.
func (m *Mock) principalEntityType(name string) string {
	switch {
	case m.users.Has(name):
		return "user"
	case m.roles.Has(name):
		return "role"
	case m.groups.Has(name):
		return "group"
	default:
		return ""
	}
}

// permissionsBoundaryDoc returns the policy document of the permissions boundary
// attached to a user or role, and ok=false when none is set or it cannot be
// resolved. Groups cannot carry a boundary.
func (m *Mock) permissionsBoundaryDoc(entityType, name string) (string, bool) {
	m.mu.RLock()

	arn := ""

	switch entityType {
	case "user":
		if u, ok := m.users.Get(name); ok {
			arn = u.permissionsBoundary
		}
	case "role":
		if rd, ok := m.roles.Get(name); ok {
			arn = rd.permissionsBoundary
		}
	}

	m.mu.RUnlock()

	if arn == "" {
		return "", false
	}

	if p, ok := m.policies.Get(arn); ok && p.PolicyDocument != "" {
		return p.PolicyDocument, true
	}

	return "", false
}

// PrincipalHasPolicies reports whether a user or role has any identity policies
// (attached, inline, or group-inherited) or a permissions boundary in effect.
// The authorization gate uses it to leave a principal with no policies defined
// unrestricted, enforcing CheckPermission only once policies exist.
//
//cloudemu:nointercept the auth gate's check before the intercepted call; no IAM operation
func (m *Mock) PrincipalHasPolicies(_ context.Context, name string) bool {
	entityType := m.principalEntityType(name)

	if len(m.gatherPrincipalDocs(entityType, name)) > 0 {
		return true
	}

	_, hasBoundary := m.permissionsBoundaryDoc(entityType, name)

	return hasBoundary
}

// CreateGroup creates a new IAM group.
func (m *Mock) CreateGroup(
	_ context.Context, cfg driver.GroupConfig,
) (*driver.GroupInfo, error) {
	if cfg.Name == "" {
		return nil, errors.Newf(
			errors.InvalidArgument, "group name is required",
		)
	}

	if err := checkName("groupName", cfg.Name, maxGroupNameLen); err != nil {
		return nil, err
	}

	if m.groups.Has(cfg.Name) {
		return nil, errors.Newf(
			errors.AlreadyExists, "group %q already exists", cfg.Name,
		)
	}

	path := cfg.Path
	if path == "" {
		path = "/"
	}

	arn := idgen.AWSARN(
		"iam", "", m.opts.AccountID, "group/"+strings.TrimPrefix(path, "/")+cfg.Name,
	)

	id, err := uniqueID("AGPA")
	if err != nil {
		return nil, err
	}

	g := &groupData{
		Name:      cfg.Name,
		ID:        id,
		ARN:       arn,
		Path:      path,
		CreatedAt: m.opts.Clock.Now().UTC().Format(timeFormat),
	}
	m.groups.Set(cfg.Name, g)

	info := toGroupInfo(g)

	return &info, nil
}

// DeleteGroup deletes the IAM group with the given name.
func (m *Mock) DeleteGroup(_ context.Context, name string) error {
	if !m.groups.Has(name) {
		return errors.Newf(
			errors.NotFound, "group %q not found", name,
		)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.groupUsers[name]) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete group %q: it still has member users (remove them first)", name)
	}

	if len(m.groupPolicies[name]) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete group %q: managed policies are still attached (detach them first)", name)
	}

	if len(m.groupInlinePolicies[name]) > 0 {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete group %q: inline policies still exist (delete them first)", name)
	}

	m.groups.Delete(name)
	delete(m.groupUsers, name)
	delete(m.groupPolicies, name)
	delete(m.groupInlinePolicies, name)

	return nil
}

// GetGroup returns the IAM group with the given name.
func (m *Mock) GetGroup(
	_ context.Context, name string,
) (*driver.GroupInfo, error) {
	g, ok := m.groups.Get(name)
	if !ok {
		return nil, errors.Newf(
			errors.NotFound, "group %q not found", name,
		)
	}

	info := toGroupInfo(g)

	return &info, nil
}

// ListGroups returns all IAM groups.
func (m *Mock) ListGroups(
	_ context.Context,
) ([]driver.GroupInfo, error) {
	all := m.groups.All()
	result := make([]driver.GroupInfo, 0, len(all))

	for _, g := range all {
		result = append(result, toGroupInfo(g))
	}

	return result, nil
}

// ListGroupMembers returns the users that belong to the given group. It exists
// for the wire layer to populate GetGroup's Users list; it is not part of the
// portable driver.
func (m *Mock) ListGroupMembers(_ context.Context, groupName string) ([]driver.UserInfo, error) {
	if !m.groups.Has(groupName) {
		return nil, errors.Newf(errors.NotFound, "group %q not found", groupName)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	members := m.groupUsers[groupName]
	result := make([]driver.UserInfo, 0, len(members))

	for userName := range members {
		u, ok := m.users.Get(userName)
		if !ok {
			continue
		}

		result = append(result, toUserInfo(u))
	}

	return result, nil
}

// AddUserToGroup adds a user to a group.
func (m *Mock) AddUserToGroup(
	_ context.Context, userName, groupName string,
) error {
	if !m.users.Has(userName) {
		return errors.Newf(
			errors.NotFound, "user %q not found", userName,
		)
	}

	if !m.groups.Has(groupName) {
		return errors.Newf(
			errors.NotFound, "group %q not found", groupName,
		)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.groupUsers[groupName] == nil {
		m.groupUsers[groupName] = make(map[string]bool)
	}

	m.groupUsers[groupName][userName] = true

	return nil
}

// RemoveUserFromGroup removes a user from a group.
func (m *Mock) RemoveUserFromGroup(
	_ context.Context, userName, groupName string,
) error {
	if !m.groups.Has(groupName) {
		return errors.Newf(
			errors.NotFound, "group %q not found", groupName,
		)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	members, ok := m.groupUsers[groupName]
	if !ok || !members[userName] {
		return errors.Newf(
			errors.NotFound,
			"user %q is not a member of group %q",
			userName, groupName,
		)
	}

	delete(members, userName)

	return nil
}

// ListGroupsForUser returns all groups a user belongs to.
func (m *Mock) ListGroupsForUser(
	_ context.Context, userName string,
) ([]driver.GroupInfo, error) {
	if !m.users.Has(userName) {
		return nil, errors.Newf(
			errors.NotFound, "user %q not found", userName,
		)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []driver.GroupInfo

	for groupName, members := range m.groupUsers {
		if !members[userName] {
			continue
		}

		g, ok := m.groups.Get(groupName)
		if !ok {
			continue
		}

		result = append(result, toGroupInfo(g))
	}

	return result, nil
}

// maxAccessKeysPerUser is the AWS quota: an IAM user may hold at most two
// access keys at a time.
const maxAccessKeysPerUser = 2

// countAccessKeys returns how many access keys currently belong to userName.
func (m *Mock) countAccessKeys(userName string) int {
	count := 0

	for _, ak := range m.accessKeys.All() {
		if ak.UserName == userName {
			count++
		}
	}

	return count
}

// CreateAccessKey creates a new access key for the given user.
func (m *Mock) CreateAccessKey(
	_ context.Context, cfg driver.AccessKeyConfig,
) (*driver.AccessKeyInfo, error) {
	if cfg.UserName == "" {
		return nil, errors.Newf(
			errors.InvalidArgument, "user name is required",
		)
	}

	if !m.users.Has(cfg.UserName) {
		return nil, errors.Newf(
			errors.NotFound, "user %q not found", cfg.UserName,
		)
	}

	// Real IAM caps a user at maxAccessKeysPerUser keys; a further create is
	// rejected with LimitExceeded (HTTP 409).
	if m.countAccessKeys(cfg.UserName) >= maxAccessKeysPerUser {
		return nil, errors.Newf(errors.ResourceExhausted,
			"Cannot exceed quota for AccessKeysPerUser: %d", maxAccessKeysPerUser)
	}

	keyID, err := m.newAccessKeyID()
	if err != nil {
		return nil, err
	}

	// The secret signs SigV4 requests, so it must be unguessable even to a
	// caller who knows the key id.
	secret, err := idgen.SecretAccessKey()
	if err != nil {
		return nil, errors.Newf(errors.Internal, "generate access key secret: %v", err)
	}

	ak := &accessKeyData{
		AccessKeyID:     keyID,
		SecretAccessKey: secret,
		UserName:        cfg.UserName,
		Status:          "Active",
		CreatedAt:       m.opts.Clock.Now().UTC().Format(timeFormat),
	}
	m.accessKeys.Set(keyID, ak)

	info := toAccessKeyInfo(ak)

	return &info, nil
}

// ImportAccessKey registers an Active access key with a caller-chosen id and
// secret for an existing user. It applies the same per-user quota as
// CreateAccessKey and refuses an id that is already registered.
func (m *Mock) ImportAccessKey(_ context.Context, userName, accessKeyID, secretAccessKey string) error {
	if accessKeyID == "" || secretAccessKey == "" {
		return errors.Newf(errors.InvalidArgument, "access key id and secret are required")
	}

	if !m.users.Has(userName) {
		return errors.Newf(errors.NotFound, "user %q not found", userName)
	}

	if m.countAccessKeys(userName) >= maxAccessKeysPerUser {
		return errors.Newf(errors.ResourceExhausted,
			"Cannot exceed quota for AccessKeysPerUser: %d", maxAccessKeysPerUser)
	}

	// SetIfAbsent checks and inserts under one lock, so two concurrent imports of
	// the same id can't overwrite each other's secret.
	if !m.accessKeys.SetIfAbsent(accessKeyID, &accessKeyData{
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		UserName:        userName,
		Status:          "Active",
		CreatedAt:       m.opts.Clock.Now().UTC().Format(timeFormat),
	}) {
		return errors.Newf(errors.AlreadyExists, "access key %q already exists", accessKeyID)
	}

	return nil
}

// maxKeyIDAttempts bounds the retries when a freshly drawn access key id is
// already taken. With 80 random bits a single collision is already unlikely.
const maxKeyIDAttempts = 5

// newAccessKeyID draws an AKIA id not already held by another key.
func (m *Mock) newAccessKeyID() (string, error) {
	for range maxKeyIDAttempts {
		id, err := idgen.AccessKeyID()
		if err != nil {
			return "", errors.Newf(errors.Internal, "generate access key id: %v", err)
		}

		if !m.accessKeys.Has(id) {
			return id, nil
		}
	}

	return "", errors.Newf(errors.Internal, "could not generate a unique access key id")
}

// DeleteAccessKey deletes an access key.
func (m *Mock) DeleteAccessKey(
	_ context.Context, userName, accessKeyID string,
) error {
	ak, ok := m.accessKeys.Get(accessKeyID)
	if !ok {
		return errors.Newf(
			errors.NotFound,
			"access key %q not found", accessKeyID,
		)
	}

	if ak.UserName != userName {
		return errors.Newf(
			errors.NotFound,
			"access key %q not found for user %q",
			accessKeyID, userName,
		)
	}

	m.accessKeys.Delete(accessKeyID)

	return nil
}

// ListAccessKeys returns all access keys for the given user.
func (m *Mock) ListAccessKeys(
	_ context.Context, userName string,
) ([]driver.AccessKeyInfo, error) {
	if !m.users.Has(userName) {
		return nil, errors.Newf(
			errors.NotFound, "user %q not found", userName,
		)
	}

	all := m.accessKeys.All()

	var result []driver.AccessKeyInfo

	for _, ak := range all {
		if ak.UserName == userName {
			result = append(result, toAccessKeyInfo(ak))
		}
	}

	return result, nil
}

// AccessKeyByID resolves an access key id to its secret and owning principal so
// the wire layer's SigV4 authentication gate can verify a request signature. It
// reports ok=false when no such key exists or the key is Inactive, which cannot
// sign requests. The secret is returned only to the
// in-process verifier and never surfaces on any wire response.
//
//cloudemu:nointercept the auth gate's lookup before the intercepted call; no IAM operation
func (m *Mock) AccessKeyByID(_ context.Context, id string) (driver.AccessKeyAuth, bool) {
	ak, ok := m.accessKeys.Get(id)
	if !ok || ak.Status == accessKeyStatusInactive {
		return driver.AccessKeyAuth{}, false
	}

	var userARN, userID string
	if u, found := m.users.Get(ak.UserName); found {
		userARN = u.ARN
		userID = u.ID
	}

	return driver.AccessKeyAuth{
		AccessKeyID:     ak.AccessKeyID,
		SecretAccessKey: ak.SecretAccessKey,
		UserName:        ak.UserName,
		UserARN:         userARN,
		UserID:          userID,
		AccountID:       m.opts.AccountID,
	}, true
}

// CreateInstanceProfile creates a new instance profile.
func (m *Mock) CreateInstanceProfile(
	_ context.Context, cfg driver.InstanceProfileConfig,
) (*driver.InstanceProfileInfo, error) {
	if cfg.Name == "" {
		return nil, errors.Newf(
			errors.InvalidArgument,
			"instance profile name is required",
		)
	}

	if m.instanceProfiles.Has(cfg.Name) {
		return nil, errors.Newf(
			errors.AlreadyExists,
			"instance profile %q already exists", cfg.Name,
		)
	}

	path := cfg.Path
	if path == "" {
		path = "/"
	}

	id, err := uniqueID("AIPA")
	if err != nil {
		return nil, err
	}

	arn := idgen.AWSARN(
		"iam", "", m.opts.AccountID,
		"instance-profile/"+strings.TrimPrefix(path, "/")+cfg.Name,
	)

	info := &driver.InstanceProfileInfo{
		ID:        id,
		Name:      cfg.Name,
		Path:      path,
		RoleName:  cfg.RoleName,
		ARN:       arn,
		CreatedAt: m.opts.Clock.Now().UTC().Format(timeFormat),
		Tags:      copyTags(cfg.Tags),
	}
	m.instanceProfiles.Set(cfg.Name, info)

	return info.Clone(), nil
}

// DeleteInstanceProfile deletes the instance profile with the given name.
func (m *Mock) DeleteInstanceProfile(
	_ context.Context, name string,
) error {
	p, ok := m.instanceProfiles.Get(name)
	if !ok {
		return errors.Newf(
			errors.NotFound,
			"instance profile %q not found", name,
		)
	}

	if p.RoleName != "" {
		return errors.Newf(errors.FailedPrecondition,
			"cannot delete instance profile %q: role %q is still associated "+
				"(remove it with RemoveRoleFromInstanceProfile first)", name, p.RoleName)
	}

	m.instanceProfiles.Delete(name)

	return nil
}

// GetInstanceProfile returns the instance profile with the given name.
func (m *Mock) GetInstanceProfile(
	_ context.Context, name string,
) (*driver.InstanceProfileInfo, error) {
	p, ok := m.instanceProfiles.Get(name)
	if !ok {
		return nil, errors.Newf(
			errors.NotFound,
			"instance profile %q not found", name,
		)
	}

	return p.Clone(), nil
}

// ListInstanceProfiles returns all instance profiles.
func (m *Mock) ListInstanceProfiles(
	_ context.Context,
) ([]driver.InstanceProfileInfo, error) {
	all := m.instanceProfiles.All()
	result := make([]driver.InstanceProfileInfo, 0, len(all))

	for _, p := range all {
		result = append(result, *p.Clone())
	}

	return result, nil
}

// AddRoleToInstanceProfile associates a role with an instance profile.
func (m *Mock) AddRoleToInstanceProfile(
	_ context.Context, profileName, roleName string,
) error {
	if !m.instanceProfiles.Has(profileName) {
		return errors.Newf(
			errors.NotFound,
			"instance profile %q not found", profileName,
		)
	}

	if !m.roles.Has(roleName) {
		return errors.Newf(
			errors.NotFound, "role %q not found", roleName,
		)
	}

	found, err := m.instanceProfiles.Mutate(profileName, func(p **driver.InstanceProfileInfo) error {
		if (*p).RoleName != "" {
			// An instance profile can contain only one role and this quota cannot be
			// increased, so a second (different) role is a limit breach, not a
			// duplicate. Real IAM returns LimitExceeded here.
			return errors.Newf(
				errors.ResourceExhausted,
				"instance profile %q already has role %q; an instance profile can contain only one role",
				profileName, (*p).RoleName,
			)
		}

		(*p).RoleName = roleName

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "instance profile %q not found", profileName)
	}

	return err
}

// RemoveRoleFromInstanceProfile removes a role from an instance profile.
func (m *Mock) RemoveRoleFromInstanceProfile(
	_ context.Context, profileName, roleName string,
) error {
	found, err := m.instanceProfiles.Mutate(profileName, func(p **driver.InstanceProfileInfo) error {
		if (*p).RoleName != roleName {
			return errors.Newf(
				errors.NotFound,
				"role %q is not associated with instance profile %q",
				roleName, profileName,
			)
		}

		(*p).RoleName = ""

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "instance profile %q not found", profileName)
	}

	return err
}

// copyTags creates a shallow copy of a tags map.
func copyTags(tags map[string]string) map[string]string {
	if tags == nil {
		return make(map[string]string)
	}

	out := make(map[string]string, len(tags))
	for k, v := range tags {
		out[k] = v
	}

	return out
}

func toUserInfo(u *userData) driver.UserInfo {
	return driver.UserInfo{
		Name:      u.Name,
		ID:        u.ID,
		ARN:       u.ARN,
		Path:      u.Path,
		Tags:      copyTags(u.Tags),
		CreatedAt: u.CreatedAt,
	}
}

func toRoleInfo(r *roleData) driver.RoleInfo {
	return driver.RoleInfo{
		Name:                r.Name,
		ID:                  r.ID,
		ARN:                 r.ARN,
		Path:                r.Path,
		Description:         r.Description,
		AssumeRolePolicyDoc: r.AssumeRolePolicyDoc,
		MaxSessionDuration:  r.MaxSessionDuration,
		CreatedAt:           r.CreatedAt,
		Tags:                copyTags(r.Tags),
	}
}

func toPolicyInfo(p *policyData) driver.PolicyInfo {
	return driver.PolicyInfo{
		Name:           p.Name,
		ID:             p.ID,
		ARN:            p.ARN,
		Path:           p.Path,
		PolicyDocument: p.PolicyDocument,
		Description:    p.Description,
	}
}

func toGroupInfo(g *groupData) driver.GroupInfo {
	return driver.GroupInfo{
		Name:      g.Name,
		ID:        g.ID,
		Path:      g.Path,
		ARN:       g.ARN,
		CreatedAt: g.CreatedAt,
	}
}

func toAccessKeyInfo(ak *accessKeyData) driver.AccessKeyInfo {
	return driver.AccessKeyInfo{
		AccessKeyID:     ak.AccessKeyID,
		SecretAccessKey: ak.SecretAccessKey,
		UserName:        ak.UserName,
		Status:          ak.Status,
		CreatedAt:       ak.CreatedAt,
	}
}

// checkName refuses a name with a character AWS does not allow, or with more
// than maxLen characters. field is the request field the message names.
func checkName(field, name string, maxLen int) error {
	if !namePattern.MatchString(name) {
		return errors.NewReasonf(errors.InvalidArgument, "ValidationError",
			"The specified value for %s is invalid. It must contain only alphanumeric characters "+
				"and/or the following: +=,.@_-", field)
	}

	// The pattern allows only ASCII, so bytes are characters here.
	if len(name) > maxLen {
		return errors.NewReasonf(errors.InvalidArgument, "ValidationError",
			"1 validation error detected: Value at '%s' failed to satisfy constraint: "+
				"Member must have length less than or equal to %d", field, maxLen)
	}

	return nil
}
